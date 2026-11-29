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
    completed = create(:execution, consumer: pending.first.consumer, status: "pass", finished_at: Time.current)
    unrelated = create(:execution)
    installation = repo.github_installation
    installation.update!(suspended_at: Time.current)
    installation.withdraw_pending_executions!

    pending.each do |execution|
      assert_equal "incomplete", execution.reload.status
      assert_equal "coverage_changed", execution.reason
    end
    assert_equal "pass", completed.reload.status
    assert_equal "pending", unrelated.reload.status
  end

  test "the settings link depends on the account kind" do
    assert_equal "https://github.com/organizations/commitkin-dev/settings/installations/88865218", github_installations(:one).settings_url
    personal = personal_installation(users(:one))
    assert_equal "https://github.com/settings/installations/#{personal.github_id}", personal.settings_url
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
