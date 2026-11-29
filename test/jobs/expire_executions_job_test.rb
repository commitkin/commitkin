require "test_helper"

class ExpireExecutionsJobTest < ActiveJob::TestCase
  test "expires overdue executions" do
    assert_called(Execution, :expire_overdue) { ExpireExecutionsJob.perform_now }
  end
end
