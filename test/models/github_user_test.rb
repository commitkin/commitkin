require "test_helper"

class GitHubUserTest < ActiveSupport::TestCase
  test "upsert_from_payload returns nil when github_id or node_id missing" do
    assert_nil GitHubUser.upsert_from_payload(node_id: "U_kgDOAA0001", login: "testuser")
    assert_nil GitHubUser.upsert_from_payload(id: 99999999, login: "testuser")
    assert_nil GitHubUser.upsert_from_payload(login: "testuser")
  end

  test "upsert_from_payload creates user when required fields present" do
    payload = { id: 99999, node_id: "U_kgDOAA9999", login: "newuser" }

    assert_difference "GitHubUser.count", 1 do
      assert_not_nil GitHubUser.upsert_from_payload(payload)
    end

    assert_equal "newuser", GitHubUser.find_by(github_id: 99999).login
  end
end
