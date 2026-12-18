require "test_helper"

class ExecutionTest < ActiveSupport::TestCase
  setup do
    @consumer = create(:consumer, :enabled, library: create(:library, repository: repositories(:one)),
      repository: create(:repository, github_installation: github_installations(:one), default_branch: "main"))
    @execution = create(:execution, consumer: @consumer, workflow_run_id: 9)
  end

  test "dispatching starts the consumer's workflow on its default branch" do
    execution = create(:execution, consumer: @consumer)
    app = @consumer.repository
    stub_github_installation_token(app.github_installation)
    stub_request(:get, "https://api.github.com/repos/#{app.full_name}/branches/main").to_return_json(body: { commit: { sha: "c" * 40 } })
    stub_request(:post, "https://api.github.com/repos/#{app.full_name}/actions/workflows/#{Execution::WORKFLOW}/dispatches")
      .with(body: hash_including(ref: "main", inputs: { execution: execution.id })).to_return_json(body: { workflow_run_id: 44 })

    execution.dispatch!

    assert_equal [ 44, "c" * 40 ], [ execution.workflow_run_id, execution.consumer_sha ]
    assert execution.dispatched_at?
  end

  test "a missing workflow settles the execution as unavailable" do
    execution = create(:execution, consumer: @consumer)
    app = @consumer.repository
    stub_github_installation_token(app.github_installation)
    stub_request(:get, "https://api.github.com/repos/#{app.full_name}/branches/main").to_return_json(body: { commit: { sha: "c" * 40 } })
    stub_request(:post, "https://api.github.com/repos/#{app.full_name}/actions/workflows/#{Execution::WORKFLOW}/dispatches").to_return(status: 404)

    execution.dispatch!

    assert_equal [ "incomplete", "workflow_unavailable" ], [ execution.reload.status, execution.reason ]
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

  test "reports retain only supported evidence and well-formed optional diagnostics" do
    pass = JSON.parse(file_fixture("runner-verdicts.json").read).fetch("attempts").fetch("pass")
    locations = (1..6).map { "test/request.rb:#{it}" }
    attempt = pass.merge("tests" => 6, "skipped" => 0, "assertions" => -1, "locations" => [ nil, *locations ],
      "selected_version" => [ "bad" ], "extra" => "unexpected")
    @execution.report!("base" => [ attempt ], "candidate" => [ pass.merge("selected_version" => "1.2.3") ],
      "environment" => { "image" => "a" * 129, "postgres" => false, "image_config" => "ruby:latest", "prepared_image" => "tag", "prepared_config" => [], "prepared_platform" => false,
        "prepared_files_v1" => "invalid", "prepared_runtime_v1" => {}, "postgres_config" => 123, "other" => "ignored" })

    assert_predicate @execution.reload, :pass?
    assert_equal pass.merge("tests" => 6, "skipped" => 0, "locations" => locations.first(5)), @execution.attempts("base").sole
    assert_equal "1.2.3", @execution.selected_version("candidate")
    assert_not @execution.evidence.key?("environment")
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
