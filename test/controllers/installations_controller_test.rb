require "test_helper"

class InstallationsControllerTest < ActionDispatch::IntegrationTest
  setup { stub_visible_repositories }

  test "requires login" do
    get installations_path

    assert_redirected_to login_path
  end

  test "lists installations for logged in user" do
    user = users(:one)
    user.update!(installations_synced_at: Time.current)
    installation = github_installations(:one)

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

    get installations_path

    assert_response :success
    assert_select "h1", text: "Downstream coverage"
    assert_select "h2", text: installation.account.login
    assert_select "option", text: repositories(:one).name
  end

  test "triggers sync job if installations are stale" do
    user = users(:one)
    user.update!(installations_synced_at: 2.hours.ago)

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

    assert_enqueued_with(job: UserInstallationsSyncJob, args: [ user ]) do
      get installations_path
    end

    assert_response :success
  end

  test "does not trigger sync job if installations are fresh" do
    user = users(:one)
    user.update!(installations_synced_at: 30.minutes.ago)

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

    assert_no_enqueued_jobs(only: UserInstallationsSyncJob) do
      get installations_path
    end

    assert_response :success
  end

  test "shows syncing state when installations_synced_at is nil" do
    user = users(:one)
    user.update!(installations_synced_at: nil)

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
    get installations_path

    assert_response :success
    assert_select "turbo-cable-stream-source"
    assert_select "p", text: "Syncing your GitHub installations…"
  end
end
