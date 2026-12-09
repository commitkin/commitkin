require "test_helper"

class ConcurrentAnalyticsTest < ActiveSupport::TestCase
  self.use_transactional_tests = false

  test "two qualifying registrations in different sessions activate their maintainer once" do
    user = create(:user)
    consents = Array.new(2) { AnalyticsConsent.create!(user:) }
    ready = Queue.new
    start = Queue.new
    workers = consents.map do |consent|
      Thread.new do
        ApplicationRecord.connection_pool.with_connection do
          ready << true
          start.pop
          consent.activate!
        end
      end
    end
    consents.size.times { ready.pop }
    consents.size.times { start << true }
    workers.each(&:value)
    assert_equal 1, AnalyticsEvent.where(distinct_id: user.id, name: "first_downstream_check_completed").count
  ensure
    user&.destroy!
  end
end
