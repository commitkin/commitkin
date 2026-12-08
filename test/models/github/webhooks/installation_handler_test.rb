require "test_helper"

class GitHub::Webhooks::InstallationHandlerTest < ActiveSupport::TestCase
  setup do
    @installation = github_installations(:one)
    @account = github_accounts(:commitkin_dev)
  end

  test "a new installation records its account and syncs repositories" do
    assert_difference [ "GitHubInstallation.count", "GitHubAccount.count" ], 1 do
      assert_enqueued_jobs 1, only: RepositorySyncJob do
        handle "created", id: 77765217, account: { id: 233905653, login: "new-org", type: "Organization" }
      end
    end

    installation = GitHubInstallation.find_by!(github_id: 77765217)
    assert_equal "new-org", installation.account.login
    assert installation.account.organization?
  end

  test "accepted permissions refresh the account login" do
    assert_no_difference "GitHubInstallation.count" do
      handle "new_permissions_accepted", id: @installation.github_id, account: { id: @account.github_id, login: "renamed", type: "Organization" }
    end

    assert_equal "renamed", @account.reload.login
  end

  test "a reinstall replaces the stale installation for the same account" do
    stub_request(:get, "https://api.github.com/orgs/#{@account.login}/installation")
      .to_return_json(body: { id: 55555555, account: { id: @account.github_id } })
    handle "created", id: 55555555, account: { id: @account.github_id, login: @account.login, type: "Organization" }

    assert_not GitHubInstallation.exists?(@installation.id)
    handle "created", id: @installation.github_id, account: { id: @account.github_id, login: @account.login, type: "Organization" }
    assert_equal 55555555, @account.reload.installation.github_id
  end

  test "an uninstall removes the installation and its repositories" do
    assert_difference [ "GitHubInstallation.count", "Repository.count" ], -1 do
      handle "deleted", id: @installation.github_id, account: { id: @account.github_id, login: @account.login, type: "Organization" }
    end
  end

  test "an uninstall Commitkin never recorded changes nothing" do
    assert_no_difference "GitHubInstallation.count" do
      handle "deleted", id: 404, account: { id: 404, login: "gone", type: "Organization" }
    end
  end

  test "uninstalling a personal installation keeps the user account" do
    user = users(:two)
    installation = personal_installation(user)

    assert_difference "GitHubInstallation.count", -1 do
      assert_no_difference "User.count" do
        handle "deleted", id: installation.github_id, account: { id: user.github_id, login: user.login, type: "User" }
      end
    end
  end

  test "suspension withdraws pending executions without syncing" do
    freeze_time do
      assert_no_enqueued_jobs only: RepositorySyncJob do
        assert_called_on_instance_of(GitHubInstallation, :withdraw_pending_executions!) do
          handle "suspend", id: @installation.github_id, suspended_at: Time.current.iso8601, account: { id: @account.github_id, login: @account.login, type: "Organization" }
        end
      end

      assert_equal Time.current, @installation.reload.suspended_at
    end
  end

  test "unsuspension clears the suspension and syncs repositories" do
    @installation.update!(suspended_at: 1.day.ago)

    assert_enqueued_with(job: RepositorySyncJob, args: [ @installation ]) do
      handle "unsuspend", id: @installation.github_id, suspended_at: nil, account: { id: @account.github_id, login: @account.login, type: "Organization" }
    end

    assert_not @installation.reload.suspended?
  end

  private

  def handle(action, **installation)
    GitHub::Webhooks::InstallationHandler.handle(action:, installation:)
  end
end
