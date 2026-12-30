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

  test "a failed retry leaves the completed baseline visible and the check incomplete" do
    pass = JSON.parse(file_fixture("runner-verdicts.json").read).fetch("attempts").fetch("pass")
    @execution.report!("base" => [ pass ], "candidate" => [], "error" => "test_timeout", "retries" => { "candidate" => "missing_result" })

    assert_predicate @execution.reload, :incomplete?
    assert_equal "test_timeout", @execution.reason
    assert_equal "missing_result", @execution.evidence.dig("retries", "candidate")
    assert_equal [ pass ], @execution.attempts("base")
    assert_empty @execution.attempts("candidate")
  end

  test "recovery removes detached verifications and redacts only detached comparison history once" do
    run = create(:comparison, library: @consumer.library)
    history = create(:execution, consumer: @consumer, comparison: run, kind: "comparison", evidence: { detail: "private" })
    verification = create(:execution, consumer: @consumer, finished_at: Time.current, status: "pass")
    Execution.where(id: [ history, verification ]).update_all(consumer_id: nil)

    Execution.erase_detached_details!

    assert_not Execution.exists?(verification.id)
    assert_equal "incomplete", history.reload.status
    assert_equal "coverage_changed", history.reason
    assert_empty history.evidence
    assert_empty history.command
    assert_not_equal @consumer.configuration_key, history.configuration_key
    assert_no_changes -> { history.reload.configuration_key } do
      Execution.erase_detached_details!
    end
    assert_equal 9, @execution.reload.workflow_run_id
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

  test "inputs include matched setup recipe metadata while preserving explicit consumer command" do
    @consumer.update!(command: "bundle exec rspec spec/custom")
    @execution.update!(command: "bundle exec rspec spec/custom", consumer_sha: "c" * 40)
    recipe = create(:setup_recipe, ecosystem: "ruby", consumer_repo: @consumer.repository.full_name,
      test_cmd: "bundle exec rspec", upstream_packages: [ @consumer.library.name ])
    stub_archive_links

    result = @execution.inputs

    assert_equal %w[bundle exec rspec spec/custom], result[:command]
    assert_equal recipe.id, result.dig(:setup_recipe, "id")
    assert_equal recipe.base_image, result.dig(:setup_recipe, "base_image")
    assert_equal recipe.green_tests, result.dig(:setup_recipe, "green_tests")
  end

  test "inputs omit setup_recipe when no verified recipe matches" do
    @execution.update!(consumer_sha: "c" * 40)
    stub_archive_links

    result = @execution.inputs

    assert_not result.key?(:setup_recipe)
    assert_equal %w[bundle exec rspec], result[:command]
  end

  private

  def stub_archive_links
    producer = @consumer.library.repository
    app = @consumer.repository
    stub_github_installation_token(producer.github_installation)
    [ @execution.base_sha, @execution.candidate_sha ].uniq.each do |sha|
      stub_request(:head, "https://api.github.com/repos/#{producer.full_name}/tarball/#{sha}")
        .to_return(status: 302, headers: { "Location" => "https://codeload.github.com/#{producer.full_name}/#{sha}" })
    end
    stub_request(:head, "https://api.github.com/repos/#{app.full_name}/tarball/#{@execution.consumer_sha}")
      .to_return(status: 302, headers: { "Location" => "https://codeload.github.com/#{app.full_name}/#{@execution.consumer_sha}" })
  end
end
