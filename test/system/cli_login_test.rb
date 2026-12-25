require "application_system_test_case"

class CLILoginSystemTest < ApplicationSystemTestCase
  test "the device list shows authorization in the browser's time zone" do
    user = users(:one)
    stub_github_access(user, repositories: [])
    user.cli_sessions.issue!(device_name: "Laptop")
    sign_in_via_github(user)
    page.current_window.resize_to(1280, 800)
    within(".site-header__desktop") { click_link "CLI" }

    timestamp = find("#cli-devices time[data-localized]")
    offset = page.evaluate_script("new Date(arguments[0]).getTimezoneOffset()", timestamp["datetime"])
    local = user.cli_sessions.sole.created_at.getlocal(-offset * 60)
    assert_includes timestamp.text, local.strftime("%B %-d, %Y %-l:%M %p")
  end

  test "sign in, authorize a CLI and revoke it independently" do
    user = users(:one)
    stub_github_access(user)
    codes = CLIDeviceAuthorization.start!(device_name: "Laptop")
    with_github_sign_in(user) do
      visit cli_login_path
      assert_current_path new_session_path
      click_button I18n.t("sessions.new.button")
      assert_current_path cli_login_path
    end
    fill_in I18n.t("cli_logins.new.code"), with: codes[:user_code]
    click_button I18n.t("cli_logins.new.continue")
    assert_text "Laptop"
    assert_text "@#{user.login}"
    click_button I18n.t("cli_logins.review.approve")
    assert_text I18n.t("cli_logins.create.approved")
    click_link I18n.t("cli_logins.create.devices")
    assert_selector "#cli-devices", text: I18n.t("cli.devices.waiting")
    token = CLIDeviceAuthorization.redeem(codes[:device_code]).fetch(:access_token)
    within("#cli-devices") do
      assert_text "Laptop"
      accept_confirm { click_button I18n.t("cli.devices.revoke") }
    end
    assert_text I18n.t("cli.devices.empty")
    assert_nil CLISession.for_token(token)
  end

  test "retry an invalid code and deny the device" do
    user = users(:one)
    stub_github_access(user)
    sign_in_via_github(user)
    codes = CLIDeviceAuthorization.start!(device_name: "Laptop")
    visit cli_login_path
    fill_in I18n.t("cli_logins.new.code"), with: "INVALID"
    click_button I18n.t("cli_logins.new.continue")
    assert_text I18n.t("cli_logins.invalid")

    fill_in I18n.t("cli_logins.new.code"), with: codes[:user_code]
    click_button I18n.t("cli_logins.new.continue")
    assert_text "Laptop"
    click_button I18n.t("cli_logins.review.deny")
    assert_text I18n.t("cli_logins.create.denied")
    click_link I18n.t("cli_logins.create.devices")
    assert_text I18n.t("cli.devices.empty")
    assert_equal "access_denied", CLIDeviceAuthorization.redeem(codes[:device_code])[:error]
  end

  test "a stale browser session asks for GitHub sign-in before code entry" do
    user = users(:one)
    stub_github_access(user)
    sign_in_via_github(user)
    with_github_sign_in(user) do
      user.forget_github_tokens!
      visit cli_login_path
      assert_current_path new_session_path
      assert_text I18n.t("cli_logins.expired")
      click_button I18n.t("sessions.new.button")
      assert_current_path cli_login_path
      assert_field I18n.t("cli_logins.new.code")
    end
  end
end
