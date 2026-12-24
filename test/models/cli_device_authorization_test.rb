require "test_helper"

class CLIDeviceAuthorizationTest < ActiveSupport::TestCase
  test "an expired code cannot be reviewed or approved, even after an earlier lookup" do
    freeze_time
    codes = CLIDeviceAuthorization.start!(device_name: "Laptop")
    authorization = CLIDeviceAuthorization.lookup(codes[:user_code])
    travel codes[:expires_in].seconds

    assert_nil CLIDeviceAuthorization.lookup(codes[:user_code])
    assert_not authorization.decide(create(:session, user: users(:one)), approve: true)
    assert_equal "expired_token", CLIDeviceAuthorization.redeem(codes[:device_code])[:error]
  end

  test "pruning removes expired requests and keeps live approvals redeemable" do
    freeze_time
    expired = CLIDeviceAuthorization.start!(device_name: "Laptop")
    travel expired[:expires_in].seconds
    active = CLIDeviceAuthorization.start!(device_name: "Desktop")
    session = create(:session, user: users(:one))
    assert CLIDeviceAuthorization.lookup(active[:user_code]).decide(session, approve: true)

    assert_difference "CLIDeviceAuthorization.count", -1 do
      CLIDeviceAuthorization.prune
    end
    assert_equal users(:one).login, CLIDeviceAuthorization.redeem(active[:device_code])[:login]
  end

  test "a revoked browser session cannot approve a pending request" do
    session = create(:session, user: users(:one))
    codes = CLIDeviceAuthorization.start!(device_name: "Laptop")
    authorization = CLIDeviceAuthorization.lookup(codes[:user_code])
    session.destroy!

    assert_not authorization.decide(session, approve: true)
    assert_equal "authorization_pending", CLIDeviceAuthorization.redeem(codes[:device_code])[:error]
  end

  uses_transaction :test_simultaneous_polls_issue_one_login
  def test_simultaneous_polls_issue_one_login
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
