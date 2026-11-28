require "test_helper"

class GitHub::Webhooks::OrganizationHandlerTest < ActiveSupport::TestCase
  setup do
    @user = users(:one)
    @payload = {
      action: "member_added",
      organization: {
        login: "commitkin"
      },
      membership: {
        user: {
          id: @user.github_id,
          login: @user.github_user.login
        }
      }
    }
  end

  test "enqueues installation sync when member exists" do
    assert_enqueued_with(job: UserInstallationsSyncJob, args: [ @user ]) do
      GitHub::Webhooks::OrganizationHandler.handle(@payload)
    end
  end

  test "no-ops when member is unknown" do
    unknown_payload = @payload.deep_dup
    unknown_payload[:membership][:user][:id] = 999_999
    unknown_payload[:membership][:user][:login] = "unknown-user"

    assert_no_enqueued_jobs(only: UserInstallationsSyncJob) do
      GitHub::Webhooks::OrganizationHandler.handle(unknown_payload)
    end
  end

  test "handles renamed action by upserting org" do
    org = github_organizations(:commitkin_dev)
    payload = {
      action: "renamed",
      installation: { id: github_installations(:one).github_id },
      organization: {
        id: org.github_id,
        node_id: org.node_id,
        login: "commitkin-renamed",
        avatar_url: org.avatar_url
      },
      changes: { login: { from: "commitkin-dev" } }
    }

    assert_no_difference "GitHubOrganization.count" do
      GitHub::Webhooks::OrganizationHandler.handle(payload)
    end

    org.reload
    assert_equal "commitkin-renamed", org.login
  end
end
