require "test_helper"

class GitHubInstallationTest < ActiveSupport::TestCase
  test "suspension withdraws pending independent runs on either side of the installation" do
    repo = repositories(:one)
    other = create(:repository)
    subscriber = create(:repository, github_installation: repo.github_installation)
    outgoing = create(:enrollment, producer: repo, app: other)
    incoming = create(:enrollment, producer: other, app: subscriber)
    pending = [ outgoing, incoming ].map do |enrollment|
      library = create(:library, repository: enrollment.producer)
      consumer = create(:consumer, :enabled, library: library, repository: enrollment.app, enrollment: enrollment)
      create(:execution, consumer: consumer)
    end
    completed = create(:execution, consumer: pending.first.consumer, status: "pass")
    unrelated = create(:execution)
    installation = repo.github_installation
    installation.update!(suspended_at: Time.current)
    installation.withdraw_pending_enrollments!

    pending.each do |execution|
      assert_equal "incomplete", execution.reload.status
      assert_equal "coverage_changed", execution.reason
    end
    assert_equal "pass", completed.reload.status
    assert_equal "pending", unrelated.reload.status
  end

  test "upsert_from_webhook! returns nil when partial payload without account" do
    installation = github_installations(:one)

    partial_payload = {
      id: installation.github_id,
      node_id: "MDIzOkludGVncmF0aW9uSW5zdGFsbGF0aW9uOTUyMzE4NTg="
    }

    assert_no_difference "GitHubInstallation.count" do
      result = GitHubInstallation.upsert_from_webhook!(partial_payload)
      assert_nil result
    end

    installation.reload
    assert_not_nil installation.account
  end

  test "upsert_from_webhook! creates installation with full payload" do
    org = create(:github_organization, github_id: 233905654, login: "test-org-full", node_id: "O_kgDOAA9999")

    full_payload = {
      id: 88888888,
      node_id: "MDIzOkludGVncmF0aW9uSW5zdGFsbGF0aW9uODg4ODg4ODg=",
      account: {
        login: "test-org-full",
        id: 233905654,
        node_id: "O_kgDOAA9999",
        type: "Organization",
        avatar_url: "https://avatars.githubusercontent.com/u/233905654?v=4"
      },
      html_url: "https://github.com/organizations/test-org-full/settings/installations/88888888",
      suspended_at: nil,
      access_tokens_url: "https://api.github.com/app/installations/88888888/access_tokens",
      repository_selection: "all",
      permissions: {},
      created_at: Time.current,
      updated_at: Time.current
    }

    assert_difference "GitHubInstallation.count", 1 do
      GitHubInstallation.upsert_from_webhook!(full_payload)
    end

    installation = GitHubInstallation.find_by(github_id: 88888888)
    assert_not_nil installation
    assert_equal org, installation.account
    assert_equal "GitHubOrganization", installation.account_type
  end

  test "active scope returns installations without suspended_at" do
    active = GitHubInstallation.active
    assert_includes active, github_installations(:one)
    assert_not_includes active, github_installations(:two)
  end

  test "suspended scope returns installations with suspended_at" do
    suspended = GitHubInstallation.suspended
    assert_includes suspended, github_installations(:two)
    assert_not_includes suspended, github_installations(:one)
  end

  test "with_rest_client raises SuspendedError when suspended" do
    installation = github_installations(:two)
    assert installation.suspended?

    error = assert_raises(GitHubInstallation::SuspendedError) do
      installation.with_rest_client { |_client| }
    end
    assert_equal installation.github_id.to_s, error.message
  end
end
