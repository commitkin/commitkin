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
      get cli_path
      assert_select "[data-controller=acquisition]", false
      with_github_sign_in(build(:user)) { get "/auth/github/callback" }
      assert_redirected_to libraries_path
    end
    post analytics_preference_path, params: { choice: "allow" }
    with_github_sign_in(users(:one)) { get "/auth/github/callback" }
    assert_equal 1, AnalyticsCounter.where(metric: "signed_in").sum(:total)
    assert_predicate cookies[Rails.configuration.x.analytics_cookie_name], :blank?
  end

  test "only the shared outreach tag overrides the broad source on measured pages" do
    headers = { "Referer" => "https://github.com/private/repo?secret=hidden" }
    { root_path => "homepage", findings_path => "findings_index", cobra_boa_path => "finding", finding_path("puma") => "finding", cli_path => "cli" }.each do |path, page|
      get path, params: { ref: "github-outreach", extra: "ignored" }, headers: headers
      assert_select "body[data-acquisition-view-value=?][data-acquisition-referrer-value=github-outreach]", "#{page}_viewed"
      assert_select "header a[data-acquisition-event=?]", "#{page}_sign_in_clicked"
      get path, params: { ref: "github-outreach/private" }, headers: headers
      assert_select "body[data-acquisition-referrer-value=github]"
    end
    get new_session_path, params: { ref: [ "github-outreach" ] }, headers: { "Referer" => "https://github.com.example.org" }
    assert_select "body[data-acquisition-referrer-value=other]"
    assert_select "form[action='/auth/github'][data-acquisition-event=sign_in_started]"
    get root_path, headers: { "Referer" => "not a URI" }
    assert_select "body[data-acquisition-referrer-value=other]"
    get root_path, headers: { "Referer" => "https://www.google.com/search?q=omitted" }
    assert_select "body[data-acquisition-referrer-value=search]"
  end

  test "browser submissions cannot mint success events or arbitrary dimensions" do
    sign_in_as users(:one)
    %w[signed_in signed_up returning_login installation_created package_registered first_package_check_completed fabricated].each do |event|
      post analytics_events_path, params: { event:, referrer_category: "github-outreach" }
      assert_response :bad_request
    end
    [ "unknown", "github-outreach/private", [ "github" ], { name: "github" } ].each do |category|
      post analytics_events_path, params: { event: "get_started_clicked", referrer_category: category }, as: :json
      assert_response :bad_request
    end
    assert_empty AnalyticsCounter.all
    post analytics_events_path, params: { event: "get_started_clicked", referrer_category: "github-outreach", ref: "ignored" }
    assert_response :no_content
    assert_equal [ "get_started_clicked", "github-outreach" ], AnalyticsCounter.pick(:metric, :referrer_category)
  end

  test "the browser endpoint rate limits repeated submissions across metrics" do
    cache = ActiveSupport::Cache::MemoryStore.new
    AnalyticsEventsController.cache_store.stub(:increment, cache.method(:increment)) do
      120.times { post analytics_events_path, params: { event: "get_started_clicked", referrer_category: "direct" } }
      assert_response :no_content
      post analytics_events_path, params: { event: "connect_clicked" }
      assert_response :too_many_requests
    end
    assert_equal 120, AnalyticsCounter.sole.total
  end

  test "only a first successful GitHub callback counts a signup" do
    user = build(:user)
    with_github_sign_in(user) do
      2.times do
        get "/auth/github/callback"
        assert_redirected_to libraries_path
      end
    end
    assert_equal({ "signed_in" => 2, "signed_up" => 1, "returning_login" => 1 }, AnalyticsCounter.group(:metric).sum(:total))
  end

  test "only authenticated install and manage clicks count and neither creates an installation" do
    post analytics_events_path, params: { event: "install_clicked" }
    assert_response :bad_request
    sign_in_as users(:one)
    stub_github_access(users(:one), repositories: [])
    get libraries_path
    %w[install_clicked manage_access_clicked].each do |event|
      assert_select "a[data-acquisition-event=?][href=?]", event, "https://github.com/apps/#{Rails.configuration.x.github_app.slug}/installations/new"
    end
    %w[install_clicked manage_access_clicked].each do |event|
      post analytics_events_path, params: { event: }
      assert_response :no_content
    end
    assert_equal %w[install_clicked manage_access_clicked], AnalyticsCounter.order(:metric).pluck(:metric)
    post analytics_preference_path, params: { choice: "decline" }
    get libraries_path
    assert_select "[data-controller=acquisition]", false
    assert_no_difference "AnalyticsCounter.sum(:total)" do
      post analytics_events_path, params: { event: "install_clicked" }
      post analytics_events_path, params: { event: "sign_in_started", referrer_category: "direct" }
    end
  end

  test "classification failures leave the landing page usable without analytics" do
    AnalyticsCounter.stub(:referrer_category, ->(*) { raise IOError }) do
      assert_error_reported(IOError) { get root_path }
    end
    assert_response :success
    assert_select "a.btn--primary[href=?]", new_session_path, text: I18n.t("home.show.setup")
    assert_select "[data-controller=acquisition]", false
  end

  test "counter failures do not block clicks, sign-in or registration" do
    user = users(:one)
    stub_github_access(user)
    repo = repositories(:one)
    stub_github_organization_membership(user, repo.owner, role: "admin")
    AnalyticsCounter.stub(:record!, ->(*) { raise IOError, "counter unavailable" }) do
      assert_error_reported(IOError) { post analytics_events_path, params: { event: "connect_clicked" } }
      assert_response :no_content
      assert_error_reported(IOError) { with_github_sign_in(user) { get "/auth/github/callback" } }
      assert_redirected_to libraries_path
      assert_error_reported(IOError) do
        post libraries_path, params: { library: { repository_id: repo.id, ecosystem: "rubygems", name: "billing", manifest_path: "billing.gemspec" } }
      end
      assert_redirected_to library_path(repo.reload.library)
    end
    assert_empty PendingFirstCheckCount.all
    assert_empty AnalyticsCounter.all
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

  test "a failed first-check count preserves the claim for the next completion" do
    library = create(:library)
    library.create_pending_first_check_count!
    AnalyticsCounter.stub(:record!, ->(*) { raise IOError }) do
      assert_error_reported(IOError) { library.count_first_check! }
    end
    assert_equal library, PendingFirstCheckCount.sole.library
    2.times { library.count_first_check! }
    assert_equal 1, AnalyticsCounter.where(metric: "first_package_check_completed").sum(:total)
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
