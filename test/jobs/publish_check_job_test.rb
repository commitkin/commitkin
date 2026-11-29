require "test_helper"

class PublishCheckJobTest < ActiveJob::TestCase
  setup { @comparison = create(:comparison) }

  test "publishes the comparison's checks" do
    assert_called(@comparison, :publish!) { PublishCheckJob.perform_now(@comparison) }
  end

  test "gives up when the pull request or repository is gone" do
    @comparison.stub(:publish!, -> { raise Octokit::NotFound }) do
      assert_no_enqueued_jobs { PublishCheckJob.perform_now(@comparison) }
    end
  end
end
