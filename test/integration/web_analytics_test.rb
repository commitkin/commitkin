require "test_helper"
require_relative "../test_helpers/github_sign_in_test_helper"

class WebAnalyticsTest < ActionDispatch::IntegrationTest
  include GitHubSignInTestHelper

  test "only signed-out public pages expose web analytics settings" do
    get root_path
    assert_select "meta[name=posthog]", false
    assert_select "link[rel=modulepreload][href*=posthog]", false

    with_web_analytics do
      host! PublicHosts::MARKETING
      https!
      [ root_path, why_path, mcp_guide_path, findings_path, cobra_boa_path, finding_path("puma") ].each do |path|
        get path
        assert_response :success
        assert_select "meta[name=posthog][content=synthetic]", count: 1
        assert_select "link[rel=canonical][href=?]", "https://www.commitkin.com#{path}"
        assert_not response.cache_control[:public]
        assert_nil cookies[Rails.configuration.x.analytics_cookie_name]
      end

      get finding_path("unknown-page")
      assert_response :not_found
      assert_select "meta[name=posthog]", false

      host! PublicHosts::APP
      [ new_session_path, privacy_path, terms_path, setup_recipes_path ].each do |path|
        get path
        assert_response :success
        assert_select "meta[name=posthog]", false
      end

      get cli_path
      assert_select "meta[name=posthog]", count: 1
    end
  end

  test "signed-in pages never enable web analytics, including the CLI device list" do
    sign_in_as users(:one)
    stub_github_access(repositories: [])
    with_web_analytics do
      [ cli_path, findings_path, why_path, mcp_guide_path, account_path ].each do |path|
        get path
        assert_response :success
        assert_select "meta[name=posthog]", false
      end
    end
  end

  test "app sign-in pauses marketing analytics without sharing the session and sign-out restores it" do
    with_web_analytics do
      https!
      host! PublicHosts::APP
      with_github_sign_in(users(:one)) { get "/auth/github/callback" }
      assert_redirected_to libraries_path
      get cli_path
      assert_select "meta[name=posthog]", false
      host! PublicHosts::MARKETING
      get mcp_guide_path
      assert_nil request.cookies[authentication_cookie_name]
      assert_select "meta[name=posthog]", false
      assert_select "header a[href=?]", "https://app.commitkin.com/session/new"

      host! PublicHosts::APP
      delete session_path
      assert_redirected_to new_session_path
      host! PublicHosts::MARKETING
      get mcp_guide_path
      assert_select "meta[name=posthog]", count: 1
    end
  end

  test "only fixed public sources and the outreach tag are exposed" do
    with_web_analytics do
      { "gist.github.com" => "github.com", "www.google.co.uk" => "google.com", "www.bing.com" => "bing.com",
        "google.com.br" => "google.com", "www.google.de" => "google.com", "google.co.jp" => "google.com",
        "duckduckgo.com" => "duckduckgo.com" }.each do |host, source|
        get why_path, headers: { "Referer" => "https://#{host}/private?token=secret" }
        assert_select "meta[name=posthog][data-source=?]", source
      end
      get why_path(ref: "github-outreach"), headers: { "Referer" => "https://example.org" }
      assert_select "meta[name=posthog][data-source=github-outreach]"
      %w[github.com.example.org google.com.example.org www.google.example.org google.invalid].each do |host|
        get root_path(ref: "github-outreach/private"), headers: { "Referer" => "https://#{host}/search" }
        assert_select "meta[name=posthog][data-source]", false
        assert_select "body[data-acquisition-referrer-value=other]"
      end
    end
  end

  test "a decline protects both hosts and can be reversed" do
    with_web_analytics do
      host! PublicHosts::MARKETING
      https!
      get root_path
      marker = css_select("meta[name=posthog]").sole["data-opt-out"]
      post analytics_preference_path, params: { choice: "decline" }
      assert_equal "1", cookies[marker]
      get why_path
      assert_select "meta[name=posthog]", false
      host! PublicHosts::APP
      get cli_path
      assert_select "meta[name=posthog]", false
      post analytics_preference_path, params: { choice: "allow" }
      assert_predicate cookies[marker], :blank?
      get cli_path
      assert_select "meta[name=posthog]", count: 1
    end
  end

  private

  def with_web_analytics(&block)
    Rails.configuration.x.stub(:posthog_project_token, "synthetic") do
      Rails.configuration.x.stub(:posthog_ingestion_host, "https://capture.example", &block)
    end
  end
end
