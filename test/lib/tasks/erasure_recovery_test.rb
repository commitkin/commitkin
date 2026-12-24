require "test_helper"

class ErasureRecoveryTest < ActiveSupport::TestCase
  test "recovery replays deletions and minimizes stored webhook and execution data" do
    Rails.application.load_tasks unless defined?(Rake::Task) && Rake::Task.task_defined?("commitkin:erasures:recover")
    task = Rake::Task["commitkin:erasures:recover"]
    task.reenable

    assert_called(Erasure::Journal, :replay!) do
      assert_called(WebhookDelivery, :minimize_stored!) do
        assert_called(Execution, :erase_detached_details!) { task.invoke }
      end
    end
  end
end
