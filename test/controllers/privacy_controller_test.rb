require "test_helper"

class PrivacyControllerTest < ActionDispatch::IntegrationTest
  test "signed-out visitors can read the policy and find support on either host" do
    %w[www.commitkin.com app.commitkin.com].each do |host|
      host! host
      get privacy_path

      assert_response :success
      assert_select "h1", "Privacy"
      assert_select "article p", text: I18n.t("privacy.show.accounts.body")
      assert_select "article p", text: I18n.t("privacy.show.accounts.details")
      assert_select "article p", text: /AppSignal/
      assert_select "article p", text: /Resend/
      assert_select "article p", text: /Cloudflare/
      assert_select "article p", text: /Hetzner/
      assert_select "article p", text: /Justin Ko/
      assert_select "article a[href='mailto:hello@justinko.dev']", text: "hello@justinko.dev"
      assert_select "article p", text: I18n.t("privacy.show.results.body")
      assert_select "article p", text: I18n.t("privacy.show.mcp.details")
      assert_select "article h2", text: I18n.t("privacy.show.migrations.heading")
      assert_select "article p", text: I18n.t("privacy.show.migrations.body")
      assert_select "article p", text: I18n.t("privacy.show.migrations.details")
      assert_select "article p", text: I18n.t("privacy.show.retention.details")
      assert_select "#analytics p", text: I18n.t("analytics.web")
      assert_select "#analytics p", text: I18n.t("analytics.visitors")
      assert_select "#analytics p", text: I18n.t("analytics.signed_in")
      assert_select "#analytics p", text: I18n.t("analytics.policy")
      assert_select "#analytics p", text: I18n.t("analytics.deletion")
      assert_select "#analytics p", text: I18n.t("analytics.choices")
      assert_select "article a[href=?]", host == "www.commitkin.com" ? "https://app.commitkin.com/account" : "/account"
      assert_select "article a[href=?]", "#{Rails.configuration.x.source_url}/issues"
      assert_select "article p", text: /after 14 days/
    end
  end
end
