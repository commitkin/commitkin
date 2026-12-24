require "test_helper"

class PullRequestCheckJobTest < ActiveJob::TestCase
  setup { @library = create(:library) }

  test "checks again shortly while GitHub computes the test merge" do
    Comparison.stub(:refresh, build(:comparison, status: "awaiting_merge")) do
      assert_enqueued_with(job: PullRequestCheckJob, args: [ @library, 31 ]) { PullRequestCheckJob.perform_now(@library, 31) }
    end
  end

  test "stops once the comparison has moved on or the PR is ineligible" do
    [ build(:comparison, status: "running"), nil ].each do |comparison|
      Comparison.stub(:refresh, comparison) do
        assert_no_enqueued_jobs(only: PullRequestCheckJob) { PullRequestCheckJob.perform_now(@library, 31) }
      end
    end
  end

  test "retries the same package and pull request after a GitHub server error" do
    Comparison.stub(:refresh, ->(*) { raise Octokit::ServerError }) do
      assert_enqueued_with(job: PullRequestCheckJob, args: [ @library, 31 ]) { PullRequestCheckJob.perform_now(@library, 31) }
    end
  end

  test "stops when the pull request is gone" do
    Comparison.stub(:refresh, ->(*) { raise Octokit::NotFound }) do
      assert_no_enqueued_jobs { PullRequestCheckJob.perform_now(@library, 31) }
    end
  end
end
