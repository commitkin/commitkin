require "test_helper"

class GitHub::Webhooks::InstallationTargetHandlerTest < ActiveSupport::TestCase
  setup do
    @installation = github_installations(:one)
    @payload = {
      action: "renamed",
      installation: { id: @installation.github_id },
      account: {
        id: 12345,
        node_id: "U_kgDOAA1234",
        login: "new-username",
        type: "User",
        avatar_url: "https://avatars.githubusercontent.com/u/12345"
      }
    }
  end

  test "renamed action updates GitHubUser and Installation for User accounts" do
    github_user = create(:github_user, github_id: 99999999, login: "old-username", node_id: "U_kgDOAA9999")
    user_installation = create(
      :github_installation,
      github_id: 77777777,
      account: github_user
    )

    payload = @payload.deep_dup
    payload[:installation][:id] = user_installation.github_id
    payload[:account][:id] = 99999999
    payload[:account][:node_id] = "U_kgDOAA9999"
    payload[:account][:login] = "new-username"

    GitHub::Webhooks::InstallationTargetHandler.handle(payload)

    github_user.reload
    assert_equal "new-username", github_user.login

    user_installation.reload
    assert_equal "new-username", user_installation.account.login
  end

  test "renamed action updates GitHubOrganization for Organization accounts" do
    org = github_organizations(:commitkin_dev)
    installation = create(:github_installation, github_id: 77777778, account: org)
    payload = @payload.deep_dup
    payload[:installation][:id] = installation.github_id
    payload[:account][:id] = org.github_id
    payload[:account][:node_id] = org.node_id
    payload[:account][:type] = "Organization"
    old_login = installation.account.login

    GitHub::Webhooks::InstallationTargetHandler.handle(payload)

    org.reload
    assert_equal "new-username", org.login

    installation.reload
    assert_equal "new-username", installation.account.login
  end

  test "renamed action updates account" do
    github_user = create(:github_user, github_id: 99999996, login: "old-username", node_id: "U_kgDOAA9996")
    installation = create(:github_installation, github_id: 99999997, account: github_user)
    payload = @payload.deep_dup
    payload[:installation][:id] = 99999997
    payload[:account][:id] = 99999996
    payload[:account][:node_id] = "U_kgDOAA9996"
    payload[:account][:login] = "new-username"

    GitHub::Webhooks::InstallationTargetHandler.handle(payload)

    github_user.reload
    assert_equal "new-username", github_user.login
  end

  test "unhandled action logs info message" do
    payload = { action: "unknown_action" }

    assert_nothing_raised do
      GitHub::Webhooks::InstallationTargetHandler.handle(payload)
    end
  end
end
