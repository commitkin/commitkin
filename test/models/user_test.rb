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

  test "from_omniauth creates user" do
    github_user = create(:github_user, github_id: 88_888, login: "testuser")
    user_data = build(:user, github_user: github_user, name: "Test User", email: "test@example.com", github_access_token: "gho_test_88888")
    stub_github_user(user_data, token: "gho_test_88888")

    assert_difference "User.count", 1 do
      assert_event_reported("user.created") do
        assert_enqueued_emails 1 do
          User.from_omniauth!(@auth_hash)
        end
      end
    end

    user = User.find_by(github_id: 88888)
    assert_not_nil user
    assert_equal "testuser", user.github_user.login
    assert_equal "Test User", user.name
    assert_equal "ghr_test_88888", user.github_refresh_token
    assert_equal Time.at(@auth_hash[:credentials][:expires_at]), user.github_token_expires_at
  end

  test "from_omniauth updates existing user" do
    github_user = create(:github_user, github_id: 88_888, login: "old")
    user = create(:user, github_user: github_user, name: "Old")
    github_user.update!(login: "testuser")
    user_data = build(:user, github_user: github_user, name: "Test User", email: "test@example.com", github_access_token: "gho_test_88888")
    stub_github_user(user_data, token: "gho_test_88888")

    assert_no_difference "User.count" do
      assert_no_event_reported("user.created") do
        assert_no_enqueued_emails do
          updated = User.from_omniauth!(@auth_hash)
          assert_equal user.id, updated.id
          assert_equal "testuser", updated.github_user.login
          assert_equal "Test User", updated.name
        end
      end
    end
  end

  test "github_client returns configured octokit client" do
    user = build(:user, github_access_token: "gho_abc")
    client = user.github_client

    assert_instance_of Octokit::Client, client
    assert_equal "gho_abc", client.access_token
  end

  test "github_client refreshes expired access token" do
    user = create(:user, github_access_token: "gho_expired", github_refresh_token: "ghr_test", github_token_expires_at: 1.hour.ago)
    stub_github_token_refresh(refresh_token: "ghr_test", access_token: "gho_refreshed", new_refresh_token: "ghr_new")

    client = user.github_client

    user.reload
    assert_equal "gho_refreshed", user.github_access_token
    assert_equal "ghr_new", user.github_refresh_token
    assert user.github_token_expires_at > 1.hour.from_now
    assert_equal "gho_refreshed", client.access_token
  end

  test "github_token_usable? clears tokens and returns false when refresh fails" do
    user = create(:user, github_access_token: "gho_expired", github_refresh_token: "ghr_bad", github_token_expires_at: 1.hour.ago)
    stub_github_token_refresh_failure

    assert_not user.github_token_usable?

    user.reload
    assert_nil user.github_access_token
    assert_nil user.github_refresh_token
    assert_nil user.github_token_expires_at
  end

  test "github_client does not refresh when token has no expiry" do
    user = create(:user, github_access_token: "gho_legacy", github_refresh_token: nil, github_token_expires_at: nil)

    assert_not_requested :post, "https://github.com/login/oauth/access_token" do
      client = user.github_client
      assert_equal "gho_legacy", client.access_token
    end
  end
end
