require "test_helper"

class HomeControllerTest < ActionDispatch::IntegrationTest
  test "visitors see local and pull request checks and the historical replay" do
    get root_path

    assert_response :success
    assert_select "title", I18n.t("home.show.title")
    assert_select "meta[name=description][content=?]", I18n.t("home.show.meta_description")
    assert_select "main a[href=?]", login_path, text: "Set up coverage"
    assert_select "main a[href=?]", runner_downloads_path, text: "Download the CLI"
    assert_select "code", text: /\Acommitkin check\z/
    assert_select "code", text: "commitkin check --json"
    assert_select "section", text: /On a pull request.*GitHub Check/m
    assert_select "section", text: /Historical replay.*Active Support 7\.0\.8\.4/m do
      assert_select "a[href=?]", "https://github.com/ruby-concurrency/concurrent-ruby/pull/1062"
    end
  end

  test "app manifest renders the downstream testing description as JSON" do
    manifest = ApplicationController.render(template: "pwa/manifest", formats: [ :json ], layout: false)
    assert_equal I18n.t("home.show.meta_description"), JSON.parse(manifest).fetch("description")
  end

  test "redirects signed-in users to installations" do
    sign_in_as users(:one)

    get root_path

    assert_redirected_to installations_path
  end
end
