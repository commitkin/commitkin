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

  test "from_omniauth creates user" do
    assert_difference "User.count", 1 do
      User.from_omniauth!(@auth_hash)
    end

    user = User.find_by(github_id: 88888)
    assert_not_nil user
    assert_equal "testuser", user.login
    assert_equal "Test User", user.name
    assert_equal "ghr_test_88888", user.github_refresh_token
    assert_equal Time.at(@auth_hash[:credentials][:expires_at]), user.github_token_expires_at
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
end
