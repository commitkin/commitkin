require "test_helper"

class SessionsControllerTest < ActionDispatch::IntegrationTest
  test "new renders login page" do
    get login_path

    assert_response :success
    assert_select "svg[aria-label='Commitkin'] #commitkin-mark"
  end

  test "new redirects authenticated user to installations" do
    user = users(:one)

    OmniAuth.config.add_mock(:github,
      provider: "github",
      uid: user.github_user.github_id.to_s,
      info: {
        nickname: user.github_user.login,
        name: user.name,
        email: user.email,
        image: user.avatar_url
      },
      credentials: {
        token: user.github_access_token,
        expires: false
      }
    )

    stub_github_user(user)

    get "/auth/github/callback"
    get login_path

    assert_redirected_to installations_path
  end

  test "create upserts user and stores session" do
    user = users(:one)

    OmniAuth.config.add_mock(:github,
      provider: "github",
      uid: user.github_user.github_id.to_s,
      info: {
        nickname: user.github_user.login,
        name: user.name,
        email: user.email,
        image: user.avatar_url
      },
      credentials: {
        token: user.github_access_token,
        expires: false
      }
    )

    stub_github_user(user)

    assert_difference -> { user.sessions.count }, 1 do
      assert_enqueued_with(job: UserInstallationsSyncJob, args: [ user ]) do
        get "/auth/github/callback"
      end
    end

    cookie_jar = ActionDispatch::Cookies::CookieJar.build(request, cookies.to_hash)
    assert_equal user.sessions.first.id, cookie_jar.signed[Rails.application.config.x.authentication_cookie_name]
    assert_redirected_to installations_path
  end

  test "destroy clears the session" do
    user = users(:one)

    OmniAuth.config.add_mock(:github,
      provider: "github",
      uid: user.github_user.github_id.to_s,
      info: {
        nickname: user.github_user.login,
        name: user.name,
        email: user.email,
        image: user.avatar_url
      },
      credentials: {
        token: user.github_access_token,
        expires: false
      }
    )

    stub_github_user(user)

    get "/auth/github/callback"

    delete logout_path

    assert_nil Current.user
    assert_redirected_to login_path
  end

  test "failure redirects back to login" do
    get "/auth/failure", params: { message: "access_denied" }

    assert_redirected_to login_path
  end
end
