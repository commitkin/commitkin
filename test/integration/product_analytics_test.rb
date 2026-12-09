require "test_helper"
require_relative "../test_helpers/github_sign_in_test_helper"

class ProductAnalyticsTest < ActionDispatch::IntegrationTest
  include GitHubSignInTestHelper

  test "consent follows an opted-in visitor across hosts and queued events respect withdrawal" do
    host! PublicHosts::MARKETING
    https!
    get root_path, headers: { "Referer" => "https://github.com/private/example?secret=omitted" }
    assert_select "input[name=referrer_category][value=github]"
    assert_select "[data-controller=acquisition]", false
    post analytics_events_path, params: { event: "connect_clicked" }
    assert_empty AnalyticsEvent.all

    post analytics_preference_path, params: { choice: "allow", return_path: "/", referrer_category: "github" }
    assert_redirected_to root_url
    follow_redirect!
    assert_select "[data-acquisition-referrer-value=github]"
    post analytics_events_path, params: { event: "homepage_viewed", referrer_category: "github", url: "private" }
    anon = AnalyticsConsent.sole
    event = anon.events.sole
    assert_equal [ anon.id, { "referrer_category" => "github" } ], [ event.distinct_id, event.properties ]
    post analytics_events_path, params: { event: "signed_in" }
    assert_response :bad_request
    host! PublicHosts::APP
    with_github_sign_in(users(:one)) { get "/auth/github/callback" }
    assert_equal users(:one), anon.reload.user
    assert_equal({ "$anon_distinct_id" => anon.id }, anon.events.find_by!(name: "$identify").properties)
    assert_equal users(:one).id, anon.events.find_by!(name: "signed_in").distinct_id

    post analytics_preference_path, params: { choice: "decline", return_path: "/privacy" }
    assert_predicate anon.reload, :revoked_at?
    assert_no_difference "AnalyticsEvent.count" do
      post analytics_events_path, params: { event: "connect_clicked" }
    end
    event.deliver!
    assert_not AnalyticsEvent.exists?(event.id)
  end

  test "signing out rotates the browser identity and another account gets its own events" do
    post analytics_preference_path, params: { choice: "allow" }
    first = AnalyticsConsent.sole
    with_github_sign_in(users(:one)) { get "/auth/github/callback" }
    delete session_path
    assert_nil AnalyticsConsent.where.not(id: first.id).sole.user
    second_user = create(:user)
    with_github_sign_in(second_user) { get "/auth/github/callback" }
    second = AnalyticsConsent.find_by!(user: second_user)
    assert_not_equal first, second
    assert_equal second_user.id, second.events.find_by!(name: "signed_in").distinct_id
  end

  test "withdrawing just after sign-out also stops the previous account's queued deliveries" do
    post analytics_preference_path, params: { choice: "allow" }
    original = AnalyticsConsent.sole
    with_github_sign_in(users(:one)) { get "/auth/github/callback" }
    delete session_path
    assert_not original.reload.revoked_at?
    post analytics_preference_path, params: { choice: "decline" }
    assert original.reload.revoked_at?
    assert_empty AnalyticsConsent.active
  end

  test "only successful registrations retain attribution" do
    user = users(:one)
    sign_in_as user
    post analytics_preference_path, params: { choice: "allow" }
    repo = repositories(:one)
    stub_github_access(user)
    stub_github_organization_membership(user, repo.owner, role: "admin")
    attrs = { repository_id: repo.id, ecosystem: "rubygems", name: "billing" }
    post libraries_path, params: { library: attrs.merge(manifest_path: "invalid") }
    assert_response :unprocessable_content
    assert_empty AnalyticsRegistration.all
    post libraries_path, params: { library: attrs.merge(manifest_path: "billing.gemspec") }
    assert_redirected_to library_path(repo.reload.library)
    assert_equal user, repo.library.analytics_registration.analytics_consent.user
    assert_equal user.id, AnalyticsEvent.find_by!(name: "package_registered").distinct_id
  end
end
