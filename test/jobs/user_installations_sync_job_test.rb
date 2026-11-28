require "test_helper"

class UserInstallationsSyncJobTest < ActiveJob::TestCase
  test "calls sync_installations on user" do
    user = Minitest::Mock.new
    user.expect(:sync_installations, nil)

    UserInstallationsSyncJob.new.perform(user)

    assert_mock user
  end

  test "retries on Octokit server errors" do
    user = users(:one)

    user.stub(:sync_installations, -> { raise Octokit::ServiceUnavailable.new }) do
      assert_enqueued_with(job: UserInstallationsSyncJob, args: [ user ]) do
        UserInstallationsSyncJob.perform_now(user)
      end
    end
  end
end
