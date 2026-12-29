require "test_helper"

class UserAccessRefreshJobTest < ActiveJob::TestCase
  test "delegates to fresh user access refresh" do
    user = users(:one)

    assert_called_on_instance_of(User::Access, :refresh_cached_access) do
      UserAccessRefreshJob.perform_now(user)
    end
  end

  test "discards expired and rate limited refreshes" do
    user = users(:one)
    user.update!(github_access_token: nil)

    assert_nothing_raised { UserAccessRefreshJob.perform_now(user) }

    user.update!(github_access_token: "gho_test")
    stub_request(:get, "https://api.github.com/user/installations").with(query: { per_page: "100" })
      .to_return_json(body: { message: "API rate limit exceeded" }, status: 403, headers: { "X-RateLimit-Remaining" => "0" })

    assert_nothing_raised { UserAccessRefreshJob.perform_now(user) }
  end
end
