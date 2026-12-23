require "test_helper"

class CLIDeviceAuthorizationTest < ActiveSupport::TestCase
  self.use_transactional_tests = false

  test "two simultaneous polls can only issue one login" do
    user = create(:user)
    codes = CLIDeviceAuthorization.start!(device_name: "Laptop")
    approval = CLIDeviceAuthorization.lookup(codes[:user_code])
    assert approval.decide(create(:session, user:), approve: true)
    ready = Queue.new
    start = Queue.new
    polls = 2.times.map do
      Thread.new do
        ActiveRecord::Base.connection_pool.with_connection do
          ready << true
          start.pop
          CLIDeviceAuthorization.redeem(codes[:device_code])
        end
      end
    end
    2.times { ready.pop }
    2.times { start << true }
    results = polls.map(&:value)
    assert_equal 1, results.count { it[:access_token] }
    assert_equal [ "expired_token" ], results.filter_map { it[:error] }
    assert_equal 1, user.cli_sessions.count
  ensure
    user&.destroy!
  end
end
