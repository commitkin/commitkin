require "test_helper"

class ExecutionTest < ActiveSupport::TestCase
  setup do
    @consumer = create(:consumer, :enabled, library: create(:library, repository: repositories(:one)),
      repository: create(:repository, github_installation: github_installations(:one)))
    @execution = create(:execution, consumer: @consumer, workflow_run_id: 9)
  end

  test "starting records the runner version once" do
    freeze_time do
      @execution.start!("2.1.0")
      assert_equal [ Time.current, Time.current, "2.1.0" ], [ @execution.started_at, @execution.heartbeat_at, @execution.runner_version ]
    end

    travel 5.minutes do
      @execution.start!("9.9.9")
      assert_equal "2.1.0", @execution.reload.runner_version
    end
  end

  test "heartbeats are written at most once a minute" do
    @execution.start!("2.1.0")

    assert_no_changes -> { @execution.reload.heartbeat_at } do
      travel(30.seconds) { @execution.heartbeat! }
    end
    assert_changes -> { @execution.reload.heartbeat_at } do
      travel(2.minutes) { @execution.heartbeat! }
    end
  end

  test "a reported runner failure records its cause and detail" do
    @execution.report!("error" => "build_failed", "detail" => "gem build: exit 1", "seconds" => 12)

    assert_equal [ "incomplete", "build_failed" ], [ @execution.status, @execution.reason ]
    assert_equal({ "detail" => "gem build: exit 1", "seconds" => 12 }, @execution.evidence)
    assert_equal "setup_failed", @consumer.reload.state
  end

  test "unknown and legacy runner errors are recorded as runner errors" do
    %w[execution_error something_new].each do |code|
      execution = create(:execution, consumer: @consumer)
      execution.report!("error" => code)
      assert_equal "runner_error", execution.reason
    end
  end

  test "overdue executions are settled with the reason their runner went quiet" do
    never_dispatched = create(:execution, consumer: @consumer, created_at: 20.minutes.ago)
    never_started = create(:execution, consumer: @consumer, dispatched_at: 31.minutes.ago, workflow_run_id: 1)
    lost = create(:execution, consumer: @consumer, dispatched_at: 10.minutes.ago, started_at: 9.minutes.ago, heartbeat_at: 6.minutes.ago, workflow_run_id: 2)
    slow = create(:execution, consumer: @consumer, dispatched_at: 2.hours.ago, started_at: 101.minutes.ago, heartbeat_at: 1.minute.ago, workflow_run_id: 3)
    healthy = create(:execution, consumer: @consumer, dispatched_at: 10.minutes.ago, started_at: 9.minutes.ago, heartbeat_at: 1.minute.ago, workflow_run_id: 4)

    Execution.expire_overdue

    assert_equal "workflow_unavailable", never_dispatched.reload.reason
    assert_equal "workflow_not_started", never_started.reload.reason
    assert_equal "runner_lost", lost.reload.reason
    assert_equal "timed_out", slow.reload.reason
    assert healthy.reload.pending?
  end
end
