require "test_helper"

class ConcurrentAnalyticsTest < ActiveSupport::TestCase
  self.use_transactional_tests = false

  test "two simultaneous completions count one package, and concurrent clicks both count" do
    library = create(:library)
    library.create_pending_first_check_count!
    ready = Queue.new
    start = Queue.new
    workers = Array.new(2) do
      Thread.new do
        ApplicationRecord.connection_pool.with_connection do
          ready << true
          start.pop
          library.count_first_check!
          AnalyticsCounter.record!("connect_clicked")
        end
      end
    end
    2.times { ready.pop }
    2.times { start << true }
    workers.each(&:value)
    assert_equal 1, AnalyticsCounter.where(metric: "first_package_check_completed").sum(:total)
    assert_equal 2, AnalyticsCounter.where(metric: "connect_clicked").sum(:total)
  ensure
    library&.destroy!
    AnalyticsCounter.delete_all
  end
end
