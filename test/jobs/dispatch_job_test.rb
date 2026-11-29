require "test_helper"

class DispatchJobTest < ActiveJob::TestCase
  setup { @execution = create(:execution) }

  test "dispatches the execution's workflow" do
    assert_called(@execution, :dispatch!) { DispatchJob.perform_now(@execution) }
  end

  test "retries when GitHub is rate limiting" do
    @execution.stub(:dispatch!, -> { raise Octokit::TooManyRequests }) do
      assert_enqueued_with(job: DispatchJob, args: [ @execution ]) { DispatchJob.perform_now(@execution) }
    end
  end
end
