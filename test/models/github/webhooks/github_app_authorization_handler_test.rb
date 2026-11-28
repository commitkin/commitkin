require "test_helper"

class GitHub::Webhooks::GitHubAppAuthorizationHandlerTest < ActiveSupport::TestCase
  setup do
    @user = users(:one)
    @payload = {
      action: "revoked",
      sender: {
        id: @user.github_id,
        login: @user.github_user.login
      }
    }
  end

  test "deletes user when authorization revoked" do
    assert_difference("User.count", -1) do
      GitHub::Webhooks::GitHubAppAuthorizationHandler.handle(@payload)
    end

    refute User.exists?(id: @user.id)
  end

  test "no-ops when user is unknown" do
    unknown_payload = @payload.deep_dup
    unknown_payload[:sender][:id] = 999_999
    unknown_payload[:sender][:login] = "unknown-user"

    assert_no_difference("User.count") do
      GitHub::Webhooks::GitHubAppAuthorizationHandler.handle(unknown_payload)
    end
  end

  test "finds user by github_id" do
    payload = {
      action: "revoked",
      sender: {
        id: @user.github_id
      }
    }

    assert_difference("User.count", -1) do
      GitHub::Webhooks::GitHubAppAuthorizationHandler.handle(payload)
    end
  end

  test "deletes personal installations and repositories when authorization revoked" do
    installation = create(:github_installation, account: @user.github_user, github_id: 55555555)
    repository = create(:repository, github_installation: installation)

    assert_difference [ "User.count", "GitHubInstallation.count", "Repository.count" ], -1 do
      GitHub::Webhooks::GitHubAppAuthorizationHandler.handle(@payload)
    end

    refute GitHubInstallation.exists?(id: installation.id)
    refute Repository.exists?(id: repository.id)
  end
end
