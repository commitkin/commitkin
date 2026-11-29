require "test_helper"

class HomeControllerTest < ActionDispatch::IntegrationTest
  test "visitors can start setup, download the CLI, and see the historical replay" do
    get root_path

    assert_response :success
    assert_select "title", "#{I18n.t("home.show.title")} · #{I18n.t("layouts.app_name")}"
    assert_select "meta[name=description][content=?]", I18n.t("home.show.meta_description")
    assert_select "main a[href=?]", login_path, text: I18n.t("home.show.connect")
    assert_select "main a[href=?]", cli_path, text: I18n.t("home.show.download")
    assert_select "code", text: /\Acommitkin check\z/
    assert_select "#how-it-works + ol li", 3
    assert_select "#outcomes ~ dl .badge", 4
    assert_select "a[href=?]", "https://github.com/ruby-concurrency/concurrent-ruby/pull/1062"
    assert_select "a[href=?]", "#{Rails.configuration.x.docs_url}#verify-and-deploy"
  end

  test "pages enforce a content security policy with a nonce for the import map" do
    get root_path

    policy = response.headers["Content-Security-Policy"]
    assert_includes policy, "default-src 'self'"
    assert_includes policy, "object-src 'none'"
    assert_includes policy, "form-action 'self' https://github.com"
    assert_select "script[type=importmap][nonce]"
  end

  test "redirects signed-in users to their gems" do
    sign_in_as users(:one)

    get root_path

    assert_redirected_to libraries_path
  end
end
