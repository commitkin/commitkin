require "test_helper"

class UserTest < ActiveSupport::TestCase
  setup do
    @auth_hash = {
      uid: "88888",
      info: {
        nickname: "testuser",
        name: "Test User",
        email: "test@example.com",
        image: "https://avatars.githubusercontent.com/u/88888"
      },
      credentials: {
        token: "gho_test_88888",
        refresh_token: "ghr_test_88888",
        expires_at: 1.hour.from_now.to_i
      }
    }
  end

  test "only a sign-in initiated after a completed personal deletion creates a new profile" do
    user = users(:one)
    @auth_hash[:uid] = user.github_id.to_s
    started_at = 1.minute.ago.to_f
    request = Erasure.remove!(owner_id: user.github_id, installation_number: nil, user:)
    assert_raises(Erasure::Pending) { User.from_omniauth!(@auth_hash, started_at:) }
    stub_request(:delete, %r{/applications/test-client/grant$}).to_return(status: 204)
    request.finish!
    assert_raises(Erasure::Pending) { User.from_omniauth!(@auth_hash, started_at:) }
    assert_raises(Erasure::Pending) { User.from_omniauth!(@auth_hash) }
    travel 1.second do
      replacement = User.from_omniauth!(@auth_hash, started_at: Time.current.to_f)
      assert_not_equal user.id, replacement.id
      assert_empty replacement.sessions
      stub_request(:post, %r{/applications/test-client/token$}).to_return_json(body: { id: 42 })
      GitHub::Webhooks::GitHubAppAuthorizationHandler.handle(action: "revoked", sender: { id: replacement.github_id })
      assert_equal @auth_hash[:credentials][:token], replacement.reload.github_access_token
    end
  end

  test "MCP authorization rechecks the browser session and GitHub access under the account lock" do
    user = users(:one)
    session = create(:session, user:)
    session.destroy!
    assert_nil user.with_mcp_authorization(session) { flunk "Accepted a signed-out session" }

    session = create(:session, user:)
    User.find(user.id).forget_github_tokens!
    assert_nil user.with_mcp_authorization(session) { flunk "Accepted stale GitHub access" }
  end

  test "from_omniauth creates user" do
    assert_no_enqueued_jobs only: SignupNotificationJob do
      assert_difference "User.count", 1 do
        User.from_omniauth!(@auth_hash)
      end
    end

    user = User.find_by(github_id: 88888)
    assert_not_nil user
    assert_equal "testuser", user.login
    assert_equal "Test User", user.name
    assert_equal "ghr_test_88888", user.github_refresh_token
    assert_equal Time.at(@auth_hash[:credentials][:expires_at]), user.github_token_expires_at
  end

  test "only the first committed GitHub sign-in queues a signup notification" do
    Rails.configuration.x.signup_notifications.stub(:recipient, "owner@example.org") do
      assert_no_enqueued_jobs only: SignupNotificationJob do
        User.transaction do
          User.from_omniauth!(@auth_hash)
          raise ActiveRecord::Rollback
        end
      end

      user = User.from_omniauth!(@auth_hash)
      User.from_omniauth!(@auth_hash)
      assert_enqueued_jobs 1, only: SignupNotificationJob
      assert_enqueued_with job: SignupNotificationJob, args: [ user ]
    end
  end

  test "signup email contains the GitHub profile and account creation time" do
    settings = ActiveSupport::OrderedOptions.new
    settings.recipient = "owner@example.org"
    settings.sender = "Commitkin <notify@example.org>"
    settings.api_key = "test-key"
    user = users(:one)
    request = stub_request(:post, "https://api.resend.com/emails").with(
      headers: { "Idempotency-Key" => "signup/#{user.id}" },
      body: { from: settings.sender, to: [ settings.recipient ], subject: "New Commitkin signup from @fixtureuser",
        text: "@fixtureuser signed up for Commitkin at #{user.created_at.utc.iso8601}.\n\nGitHub profile: https://github.com/fixtureuser\n" }
    ).to_return_json(body: { id: SecureRandom.uuid })

    Rails.configuration.x.stub(:signup_notifications, -> { settings }) { user.deliver_signup_notification }
    assert_requested request, times: 1
  end

  test "from_omniauth updates an existing user's login and token" do
    user = users(:one)
    @auth_hash[:uid] = user.github_id.to_s

    assert_no_difference "User.count" do
      updated = User.from_omniauth!(@auth_hash)
      assert_equal user.id, updated.id
      assert_equal "testuser", updated.login
      assert_equal "Test User", updated.name
      assert_equal "gho_test_88888", updated.github_access_token
    end
  end

  test "github_client returns configured octokit client" do
    user = build(:user, github_access_token: "gho_abc")
    client = user.github_client

    assert_instance_of GitHub::API::AccessTokenRESTClient, client
    assert_equal "gho_abc", client.access_token
  end

  test "github_client refreshes expired access token" do
    user = users(:one)
    user.update!(github_access_token: "gho_expired", github_refresh_token: "ghr_test", github_token_expires_at: 1.hour.ago)
    stub_github_token_refresh(refresh_token: "ghr_test", access_token: "gho_refreshed", new_refresh_token: "ghr_new")

    client = user.github_client

    user.reload
    assert_equal "gho_refreshed", user.github_access_token
    assert_equal "ghr_new", user.github_refresh_token
    assert user.github_token_expires_at > 1.hour.from_now
    assert_equal "gho_refreshed", client.access_token
  end

  test "github_token_usable? clears tokens and returns false when refresh fails" do
    user = users(:one)
    user.update!(github_access_token: "gho_expired", github_refresh_token: "ghr_bad", github_token_expires_at: 1.hour.ago)
    stub_github_token_refresh_failure

    assert_not user.github_token_usable?

    user.reload
    assert_nil user.github_access_token
    assert_nil user.github_refresh_token
    assert_nil user.github_token_expires_at
  end

  test "github_client does not refresh when token has no expiry" do
    user = users(:one)
    user.update!(github_access_token: "gho_legacy")

    assert_not_requested :post, "https://github.com/login/oauth/access_token" do
      client = user.github_client
      assert_equal "gho_legacy", client.access_token
    end
  end

  test "refresh_github_token_if_needed skips refresh when another process already rotated the token" do
    user = users(:one)
    user.update!(github_access_token: "gho_expired", github_refresh_token: "ghr_old", github_token_expires_at: 1.hour.ago)
    stale_instance = User.find(user.id)
    user.update!(github_access_token: "gho_fresh", github_refresh_token: "ghr_fresh", github_token_expires_at: 8.hours.from_now)

    stale_instance.refresh_github_token_if_needed

    assert_not_requested :post, "https://github.com/login/oauth/access_token"
    assert_equal "gho_fresh", stale_instance.github_access_token
  end
end
