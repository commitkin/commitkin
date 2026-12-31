require "test_helper"
require_relative "../test_helpers/github_sign_in_test_helper"

class SessionsControllerTest < ActionDispatch::IntegrationTest
  include GitHubSignInTestHelper

  test "new renders the GitHub sign-in form" do
    host! "app.commitkin.com"
    get new_session_path

    assert_response :success
    assert_equal "no-store", response.headers["Cache-Control"]
    assert_select ".site-header", count: 0
    assert_select ".site-footer", count: 0
    assert_select "a.auth-shell__home[href=?][aria-label=?] #commitkin-mark", "https://www.commitkin.com/", I18n.t("layouts.home")
    assert_select "footer.auth-shell__footer a[href=?]", "https://www.commitkin.com/terms", text: I18n.t("layouts.auth.terms")
    assert_select "footer.auth-shell__footer a[href=?]", "https://www.commitkin.com/privacy", text: I18n.t("layouts.auth.privacy")
    assert_select "main h1", text: I18n.t("sessions.new.heading")
    assert_select "main p.auth-card__lead", text: /Sign in or create an account with GitHub/
    assert_select "main a[href=?]", Rails.configuration.x.source_url, text: I18n.t("shared.open_source")
    assert_select "form[action='/auth/github'][method='post']"
    assert_select "form[action='/auth/developer']", count: 0
    assert_select "main p.auth-card__note", text: I18n.t("sessions.new.note")
  end

  test "development offers a POST to start demo sign-in" do
    Rails.env.stub(:development?, true) { get new_session_path }

    assert_select "form[action='/auth/developer'][method='post']" do
      assert_select "button", text: I18n.t("sessions.new.demo_button")
      assert_select "input[name=login][value=demo]"
    end
  end

  test "new recognizes an existing session cookie and redirects to packages" do
    sign_in_as users(:one)

    get new_session_path

    assert_redirected_to libraries_path
  end

  test "the GitHub callback creates a session and redirects to packages" do
    user = users(:one)

    assert_difference -> { user.sessions.count }, 1 do
      with_github_sign_in(user) { get "/auth/github/callback" }
    end

    cookie_jar = ActionDispatch::Cookies::CookieJar.build(request, cookies.to_hash)
    assert_includes cookies.to_hash.keys, "commitkin_session"
    assert_equal user.sessions.sole.id, cookie_jar.signed[:commitkin_session]
    assert_redirected_to libraries_path
  end

  test "sign-in returns to the protected URL including its query string" do
    destination = comparisons_path(page: 2)
    get destination
    assert_redirected_to new_session_path
    follow_redirect!
    assert_select ".auth-card__return", text: I18n.t("sessions.new.return")

    with_github_sign_in(users(:one)) { get "/auth/github/callback" }

    assert_redirected_to destination
  end

  test "signing in while already authenticated replaces the previous session record" do
    sign_in_as users(:one)
    previous = users(:one).sessions.sole

    assert_no_difference -> { Session.count } do
      with_github_sign_in(users(:one)) { get "/auth/github/callback" }
    end

    assert_not Session.exists?(previous.id)
    assert_redirected_to libraries_path
  end

  test "sign-out invalidates the session even if the cookie is replayed" do
    sign_in_as users(:one)
    old_cookie = cookies[authentication_cookie_name]

    assert_difference -> { Session.count }, -1 do
      delete session_path
    end
    assert_redirected_to new_session_path, status: :see_other
    assert_predicate cookies[authentication_cookie_name], :blank?

    cookies[authentication_cookie_name] = old_cookie
    get libraries_path
    assert_redirected_to new_session_path
  end

  test "new clears sign-in flash alerts before redirecting an authenticated user" do
    get "/auth/failure", params: { message: "authenticity_error", strategy: "github" }
    assert_redirected_to new_session_path
    assert_equal I18n.t("sessions.failure.default"), flash[:alert]

    sign_in_as users(:one)
    stub_github_access(users(:one))

    get new_session_path

    assert_redirected_to libraries_path
    assert_nil flash[:alert]
    follow_redirect!
    assert_response :success
    assert_select ".flash--alert", count: 0
  end

  test "submitting a stale sign-in form while already authenticated redirects to packages without an alert" do
    previous = ActionController::Base.allow_forgery_protection
    ActionController::Base.allow_forgery_protection = true
    user = users(:one)
    stub_github_access(user)

    get new_session_path
    stale_token = response.parsed_body.at_css("form[action='/auth/github'] input[name='authenticity_token']")["value"]

    with_github_sign_in(user) { get "/auth/github/callback" }
    assert_redirected_to libraries_path

    post "/auth/github", params: { authenticity_token: stale_token }
    assert_equal "/auth/failure", URI(response.location).path

    follow_redirect!
    assert_redirected_to libraries_path
    assert_nil flash[:alert]

    follow_redirect!
    assert_response :success
    assert_select ".flash--alert", count: 0
  ensure
    ActionController::Base.allow_forgery_protection = previous
  end

  test "an authenticated auth failure from account verification returns to account with a verification alert" do
    user = users(:one)
    sign_in_as user
    stub_github_access(user)
    stub_github_organization_membership(user, github_installations(:one).account.login, role: "admin")

    get "/auth/failure", params: { message: "access_denied", origin: account_path, strategy: "github" }
    assert_redirected_to account_path
    assert_equal I18n.t("sessions.failure.verification"), flash[:alert]
    follow_redirect!
    assert_select "p.flash--alert[role=alert]", text: I18n.t("sessions.failure.verification")

    get "/auth/failure", params: { message: "authenticity_error", strategy: "github" }, headers: { "Referer" => account_url }
    assert_redirected_to account_path
    assert_equal I18n.t("sessions.failure.verification"), flash[:alert]
    follow_redirect!
    assert_select "p.flash--alert[role=alert]", text: I18n.t("sessions.failure.verification")

    get "/auth/failure", params: { message: "access_denied", origin: "https://evil.example/account", strategy: "github" }
    assert_redirected_to libraries_path
    assert_nil flash[:alert]
  end

  test "a denied GitHub callback returns to sign-in without creating a session" do
    Rails.configuration.x.signup_notifications.stub(:recipient, "owner@example.org") do
      assert_no_difference -> { Session.count } do
        get "/auth/github/callback", params: { error: "access_denied" }
        assert_equal "/auth/failure", URI(response.location).path
        follow_redirect!
        assert_redirected_to new_session_path
      end
      assert_no_enqueued_jobs only: SignupNotificationJob
    end
    assert_nil cookies[authentication_cookie_name]
  end

  test "a queue outage is reported without preventing signup or session creation" do
    user = build(:user)
    Rails.configuration.x.signup_notifications.stub(:recipient, "owner@example.org") do
      SignupNotificationJob.stub(:perform_later, ->(*) { raise IOError, "queue unavailable" }) do
        assert_error_reported(IOError) do
          with_github_sign_in(user) { get "/auth/github/callback" }
        end
      end
    end
    assert_redirected_to libraries_path
    assert_equal 1, User.find_by!(github_id: user.github_id).sessions.count
  end
end
