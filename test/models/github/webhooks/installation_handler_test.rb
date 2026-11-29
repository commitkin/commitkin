require "test_helper"

class GitHub::Webhooks::InstallationHandlerTest < ActiveSupport::TestCase
  def setup
    @installation_payload = {
      id: 77765217,
      client_id: "test-client",
      account: {
        login: "new-org",
        id: 233905653,
        node_id: "O_kgDOAA7776",
        type: "Organization",
        avatar_url: "https://avatars.githubusercontent.com/u/233905653?v=4"
      },
      html_url: "https://github.com/organizations/new-org/settings/installations/77765217",
      suspended_at: nil,
      access_tokens_url: "https://api.github.com/app/installations/77765217/access_tokens",
      repository_selection: "all",
      permissions: {},
      created_at: Time.current,
      updated_at: Time.current
    }
  end

  test "handles installation created action" do
    payload = {
      action: "created",
      installation: @installation_payload
    }

    assert_difference "GitHubInstallation.count", 1 do
      assert_event_reported("webhooks.github.installation.created", payload: { installation_id: 77765217 }) do
        assert_enqueued_emails 1 do
          GitHub::Webhooks::InstallationHandler.handle(payload)
        end
      end
    end

    installation = GitHubInstallation.find_by(github_id: 77765217)
    assert_not_nil installation
    assert_equal "new-org", installation.account.login
    assert_equal "GitHubOrganization", installation.account_type
  end

  test "handles installation updated action" do
    old_user = create(:github_user, github_id: 233905652, login: "old-login", node_id: "U_kgDOAA6666")
    create(
      :github_installation,
      github_id: 66665216,
      account: old_user,
      html_url: "https://github.com/organizations/old-login/settings/installations/66665216"
    )

    # Update the payload to match the existing installation
    updated_payload = @installation_payload.merge(id: 66665216)

    payload = {
      action: "new_permissions_accepted",
      installation: updated_payload
    }

    assert_no_difference "GitHubInstallation.count" do
      assert_event_reported("webhooks.github.installation.new_permissions_accepted", payload: { installation_id: 66665216 }) do
        assert_no_enqueued_emails do
          GitHub::Webhooks::InstallationHandler.handle(payload)
        end
      end
    end

    installation = GitHubInstallation.find_by(github_id: 66665216)
    assert_equal "new-org", installation.account.login
    assert_equal "GitHubOrganization", installation.account_type
  end

  test "handles installation deleted action" do
    installation = github_installations(:one)
    org = github_organizations(:commitkin_dev)

    payload = {
      action: "deleted",
      installation: {
        id: installation.github_id,
        client_id: "test-client",
        account: {
          id: org.github_id,
          node_id: org.node_id,
          login: org.login,
          type: "Organization",
          avatar_url: org.avatar_url
        },
        html_url: installation.html_url,
        suspended_at: nil
      }
    }

    assert_difference "GitHubInstallation.count", -1 do
      assert_event_reported("webhooks.github.installation.deleted", payload: { installation_id: installation.github_id }) do
        GitHub::Webhooks::InstallationHandler.handle(payload)
      end
    end

    assert_raises(ActiveRecord::RecordNotFound) do
      GitHubInstallation.find(installation.id)
    end
  end

  test "handles installation deleted when installation not found" do
    payload = {
      action: "deleted",
      installation: @installation_payload
    }

    assert_no_difference "GitHubInstallation.count" do
      GitHub::Webhooks::InstallationHandler.handle(payload)
    end
  end

  test "deletes user when personal installation is uninstalled" do
    user = create(:user)
    installation = create(:github_installation, account: user.github_user, github_id: 44444444)

    payload = {
      action: "deleted",
      installation: {
        id: installation.github_id,
        client_id: "test-client",
        account: {
          id: user.github_user.github_id,
          node_id: user.github_user.node_id,
          login: user.github_user.login,
          type: "User",
          avatar_url: user.github_user.avatar_url
        },
        html_url: installation.html_url,
        suspended_at: nil
      }
    }

    assert_difference [ "GitHubInstallation.count", "User.count" ], -1 do
      GitHub::Webhooks::InstallationHandler.handle(payload)
    end

    refute User.exists?(id: user.id)
  end

  test "handles installation suspend action" do
    installation = github_installations(:one)
    org = github_organizations(:commitkin_dev)

    freeze_time do
      payload = {
        action: "suspend",
        installation: {
          id: installation.github_id,
          suspended_at: Time.current.iso8601,
          account: {
            id: org.github_id,
            node_id: org.node_id,
            login: org.login,
            type: "Organization",
            avatar_url: org.avatar_url
          },
          html_url: installation.html_url,
          access_tokens_url: installation.default_access_tokens_url,
          repository_selection: "all",
          permissions: {},
          created_at: Time.current,
          updated_at: Time.current
        }
      }

      assert_no_enqueued_jobs only: RepositorySyncJob do
        assert_event_reported("webhooks.github.installation.suspended", payload: { installation_id: installation.github_id }) do
          assert_called_on_instance_of(GitHubInstallation, :withdraw_pending_enrollments!) do
            GitHub::Webhooks::InstallationHandler.handle(payload)
          end
        end
      end

      installation.reload
      assert installation.suspended?
      assert_equal Time.current, installation.suspended_at
    end
  end

  test "handles installation unsuspend action" do
    installation = github_installations(:one)
    org = github_organizations(:commitkin_dev)
    installation.update!(suspended_at: 1.day.ago)
    installation.reload
    assert installation.suspended?

    payload = {
      action: "unsuspend",
      installation: {
        id: installation.github_id,
        suspended_at: nil,
        account: {
          id: org.github_id,
          node_id: org.node_id,
          login: org.login,
          type: "Organization",
          avatar_url: org.avatar_url
        },
        html_url: installation.html_url,
        access_tokens_url: installation.default_access_tokens_url,
        repository_selection: "all",
        permissions: {},
        created_at: Time.current,
        updated_at: Time.current
      }
    }

    assert_enqueued_with(job: RepositorySyncJob, args: [ installation ]) do
      assert_event_reported("webhooks.github.installation.unsuspended", payload: { installation_id: installation.github_id }) do
        GitHub::Webhooks::InstallationHandler.handle(payload)
      end
    end

    installation.reload
    assert_not installation.suspended?
    assert_nil installation.suspended_at
  end

  test "handles missing installation gracefully" do
    payload = {
      action: "created"
    }

    assert_no_difference "GitHubInstallation.count" do
      GitHub::Webhooks::InstallationHandler.handle(payload)
    end
  end

  test "handles blank installation gracefully" do
    payload = {
      action: "created",
      installation: nil
    }

    assert_no_difference "GitHubInstallation.count" do
      GitHub::Webhooks::InstallationHandler.handle(payload)
    end
  end
end
