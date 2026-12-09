require "test_helper"
require_relative "../test_helpers/github_sign_in_test_helper"

class ProductAnalyticsTest < ActionDispatch::IntegrationTest
  include GitHubSignInTestHelper

  test "anonymous collection stores coarse counters and respects the opt-out across hosts" do
    host! PublicHosts::MARKETING
    https!
    get root_path, headers: { "Referer" => "https://github.com/private/example?secret=omitted" }
    assert_select "[data-acquisition-referrer-value=github]"
    assert_nil cookies[Rails.configuration.x.analytics_cookie_name]
    2.times do
      post analytics_events_path, params: { event: "homepage_viewed", referrer_category: "github", url: "private" }
    end
    counter = AnalyticsCounter.sole
    assert_equal [ "homepage_viewed", "github", 2 ], [ counter.metric, counter.referrer_category, counter.total ]
    post analytics_events_path, params: { event: "signed_in" }
    assert_response :bad_request
    post analytics_events_path, params: { event: "homepage_viewed", referrer_category: "private/path" }
    assert_response :bad_request

    post analytics_preference_path, params: { choice: "decline" }
    assert_redirected_to privacy_url(anchor: "analytics")
    host! PublicHosts::APP
    assert_no_difference "AnalyticsCounter.sum(:total)" do
      with_github_sign_in(users(:one)) { get "/auth/github/callback" }
      post analytics_events_path, params: { event: "connect_clicked" }
    end
    post analytics_preference_path, params: { choice: "allow" }
    with_github_sign_in(users(:one)) { get "/auth/github/callback" }
    assert_equal 1, AnalyticsCounter.where(metric: "signed_in").sum(:total)
    assert_predicate cookies[Rails.configuration.x.analytics_cookie_name], :blank?
  end

  test "marketing collection accepts same-origin JSON without starting a session" do
    host! PublicHosts::MARKETING
    https!
    ActionController::Base.with(allow_forgery_protection: true) do
      get root_path
      assert_nil response.headers["Set-Cookie"]
      post analytics_events_path, as: :json, params: { event: "connect_clicked" }, headers: { "Origin" => "https://#{PublicHosts::MARKETING}" }
      assert_response :no_content
      assert_nil response.headers["Set-Cookie"]
      assert_no_difference "AnalyticsCounter.sum(:total)" do
        post analytics_events_path, as: :json, params: { event: "connect_clicked" }, headers: { "Origin" => "https://example.net" }
        assert_response :unprocessable_content
      end
    end
  end

  test "legacy signed choices preserve declines and retire old browser identifiers" do
    name = Rails.configuration.x.analytics_cookie_name
    host! PublicHosts::MARKETING
    https!
    get privacy_path
    [ [ [ "declined" ], true ], [ [ SecureRandom.uuid ], false ] ].each do |value, declined|
      jar = ActionDispatch::Cookies::CookieJar.build(request, {})
      jar.signed[name] = value
      get root_path, headers: { "Cookie" => "#{name}=#{Rack::Utils.escape(jar[name])}" }
      assert_select "[data-controller=acquisition]", count: declined ? 0 : 1
      refute_equal jar[name], cookies[name]
    end
  end

  test "only a successful counted registration starts a first-check milestone" do
    user = users(:one)
    sign_in_as user
    repo = repositories(:one)
    stub_github_access(user)
    stub_github_organization_membership(user, repo.owner, role: "admin")
    attrs = { repository_id: repo.id, ecosystem: "rubygems", name: "billing" }
    post libraries_path, params: { library: attrs.merge(manifest_path: "invalid") }
    assert_response :unprocessable_content
    assert_empty PendingFirstCheckCount.all
    assert_empty AnalyticsCounter.all
    post libraries_path, params: { library: attrs.merge(manifest_path: "billing.gemspec") }
    assert_redirected_to library_path(repo.reload.library)
    assert_equal repo.library, PendingFirstCheckCount.sole.library
    assert_equal 1, AnalyticsCounter.where(metric: "package_registered").sum(:total)
  end

  test "a registration made while opted out never contributes a first check" do
    user = users(:one)
    sign_in_as user
    repo = repositories(:one)
    stub_github_access(user)
    stub_github_organization_membership(user, repo.owner, role: "admin")
    post analytics_preference_path, params: { choice: "decline" }
    post libraries_path, params: { library: { repository_id: repo.id, ecosystem: "rubygems", name: "billing", manifest_path: "billing.gemspec" } }
    assert_redirected_to library_path(repo.reload.library)
    repo.library.count_first_check!
    assert_empty AnalyticsCounter.all
  end
end
