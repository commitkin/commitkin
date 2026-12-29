require "test_helper"
require_relative "../test_helpers/github_sign_in_test_helper"

class SessionsControllerTest < ActionDispatch::IntegrationTest
  include GitHubSignInTestHelper

  test "new renders the GitHub sign-in form" do
    host! "app.commitkin.com"
    get new_session_path

    assert_response :success
    assert_select ".site-header a[href=?]", new_session_path, count: 0
    assert_select "footer a[href=?][aria-label=?]", "https://www.commitkin.com/", I18n.t("layouts.home")
    assert_select "main p", text: I18n.t("sessions.new.explanation")
    assert_select "main p", text: /Commitkin is free and open source/
    assert_select "main a[href=?]", "https://www.commitkin.com/privacy"
    assert_select "svg[aria-label=?] #commitkin-mark", I18n.t("layouts.app_name")
    assert_select "form[action='/auth/github'][method='post']"
    assert_select "form[action='/auth/developer']", count: 0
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
