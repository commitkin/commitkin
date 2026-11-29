require "test_helper"

class GitHub::Webhooks::InstallationTargetHandlerTest < ActiveSupport::TestCase
  test "a renamed account updates the login every repository name is built from" do
    account = github_accounts(:commitkin_dev)

    GitHub::Webhooks::InstallationTargetHandler.handle(
      action: "renamed",
      installation: { id: github_installations(:one).github_id },
      account: { id: account.github_id, login: "renamed-org", type: "Organization" }
    )

    assert_equal "renamed-org", account.reload.login
    assert_equal "renamed-org/commitkin", repositories(:one).reload.full_name
  end

  test "a renamed account Commitkin has never seen is ignored" do
    assert_no_difference "GitHubAccount.count" do
      GitHub::Webhooks::InstallationTargetHandler.handle(action: "renamed", account: { id: 404, login: "someone", type: "User" })
    end
  end

  test "other actions change nothing" do
    assert_no_changes -> { github_accounts(:commitkin_dev).reload.login } do
      GitHub::Webhooks::InstallationTargetHandler.handle(action: "unknown_action", account: { id: github_accounts(:commitkin_dev).github_id, login: "x" })
    end
  end
end
