require "test_helper"

class GitHub::Webhooks::GitHubAppAuthorizationHandlerTest < ActiveSupport::TestCase
  setup do
    @user = users(:one)
    session = create(:session, user: @user)
    @user.rotate_cli_token!
    @device_token = @user.cli_sessions.issue!(device_name: "Laptop")
    @codes = CLIDeviceAuthorization.start!(device_name: "Desktop")
    assert CLIDeviceAuthorization.lookup(@codes[:user_code]).decide(session, approve: true)
    @payload = { action: "revoked", sender: { id: @user.github_id } }
  end

  test "revocation signs the user out everywhere and keeps the account" do
    assert_no_difference "User.count" do
      GitHub::Webhooks::GitHubAppAuthorizationHandler.handle(@payload)
    end

    @user.reload
    assert_nil @user.github_access_token
    assert_nil @user.cli_token_digest
    assert_empty @user.sessions
    assert_nil User.for_cli_token(@device_token)
    assert_equal "expired_token", CLIDeviceAuthorization.redeem(@codes[:device_code])[:error]
  end

  test "revocation keeps the user's personal installation and repositories" do
    installation = personal_installation(@user)
    create(:repository, github_installation: installation)

    assert_no_difference [ "GitHubInstallation.count", "Repository.count" ] do
      GitHub::Webhooks::GitHubAppAuthorizationHandler.handle(@payload)
    end
  end

  test "an unknown sender changes nothing" do
    assert_no_changes -> { @user.reload.github_access_token } do
      GitHub::Webhooks::GitHubAppAuthorizationHandler.handle(action: "revoked", sender: { id: 999_999 })
    end
  end
end
