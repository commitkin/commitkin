require "application_system_test_case"

class SelfServiceDeletionTest < ApplicationSystemTestCase
  test "a phone visitor reauthenticates, deletes their profile and checks the receipt after signing out" do
    user = create(:user)
    stub_github_access(user, repositories: [])
    stub_request(:get, "https://api.github.com/users/#{user.login}/installation").to_return(status: 404)
    stub_request(:delete, %r{/applications/test-client/grant$}).to_return(status: 204)

    page.current_window.resize_to(390, 844)
    sign_in_via_github(user)
    find("button[aria-controls=site-menu]").click
    click_link I18n.t("navigation.account_settings")
    assert_no_button I18n.t("accounts.show.delete")
    with_github_sign_in(user) do
      click_button I18n.t("accounts.show.verify")
      assert_button I18n.t("accounts.show.delete")
    end
    click_button I18n.t("accounts.show.delete")
    assert_text I18n.t("erasures.show.pending")
    perform_enqueued_jobs(only: ErasureJob)
    click_link I18n.t("erasures.show.refresh")
    assert_text I18n.t("erasures.show.complete")
    assert_not User.exists?(user.id)
    visit account_path
    assert_current_path new_session_path
  end

  test "a desktop administrator can remove an organization while staying signed in" do
    user = users(:one)
    installation = github_installations(:one)
    stub_github_access(user)
    stub_github_organization_membership(user, installation.account.login, role: "admin")
    stub_request(:get, "https://api.github.com/app/installations/#{installation.github_id}").to_return(status: 404)
    page.current_window.resize_to(1400, 1000)
    sign_in_via_github(user)
    find("button[aria-controls=account-menu]").click
    click_link I18n.t("navigation.account_settings")
    assert_text repositories(:one).full_name
    with_github_sign_in(user) do
      click_button I18n.t("accounts.show.verify")
      click_button I18n.t("accounts.show.uninstall", owner: installation.account.login)
    end
    assert_text I18n.t("erasures.show.pending")
    perform_enqueued_jobs(only: ErasureJob)
    click_link I18n.t("erasures.show.refresh")
    assert_text I18n.t("erasures.show.complete")
    assert User.exists?(user.id)
    assert_not GitHubInstallation.exists?(installation.id)
  end
end
