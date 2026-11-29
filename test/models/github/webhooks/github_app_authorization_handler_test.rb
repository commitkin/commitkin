require "test_helper"

class GitHub::Webhooks::GitHubAppAuthorizationHandlerTest < ActiveSupport::TestCase
  setup do
    @user = users(:one)
    @user.sessions.create!
    @user.update!(cli_token_digest: Digest::SHA256.hexdigest("ck_#{"a" * 64}"))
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
  end

  test "revocation keeps the user's personal installation and repositories" do
    installation = create(:github_installation, account: @user.github_user)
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
