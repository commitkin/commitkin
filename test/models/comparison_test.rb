require "test_helper"

class ComparisonTest < ActiveSupport::TestCase
  setup do
    @library = create(:library, repository: repositories(:one))
    @repository = @library.repository
    stub_github_installation_token(@repository.github_installation)
  end

  test "a PR without a verified merge waits for GitHub, then reports a conflict" do
    stub_pull_request(mergeable: nil, merge_commit_sha: nil)

    comparison = Comparison.refresh(@library, 31)
    assert comparison.awaiting_merge?
    assert_equal "in_progress", comparison.verdict

    travel Comparison::MERGE_WAIT + 1.minute do
      assert Comparison.refresh(@library, 31).conflict?
      assert_equal "neutral", comparison.reload.verdict
    end
  end

  test "a PR GitHub reports as unmergeable conflicts at once" do
    stub_pull_request(mergeable: false, merge_commit_sha: nil)

    assert Comparison.refresh(@library, 31).conflict?
  end

  test "a same-repository PR with a verified merge runs every eligible consumer" do
    consumer = create(:consumer, :enabled, library: @library)
    stub_pull_request

    assert_enqueued_jobs(1, only: DispatchJob) { Comparison.refresh(@library, 31) }
    comparison = @library.comparisons.sole
    assert comparison.running?
    execution = comparison.executions.sole
    assert_equal [ consumer, "comparison", "m" * 40, consumer.locked_version ], [ execution.consumer, execution.kind, execution.candidate_sha, execution.locked_version ]
  end

  test "dispatching a comparison keeps an enabled consumer's explicit command ahead of a matched setup recipe" do
    consumer = create(:consumer, :enabled, library: @library, command: "bundle exec rspec spec/explicit")
    create(:setup_recipe, ecosystem: "ruby", consumer_repo: consumer.repository.full_name,
      test_cmd: "bundle exec rspec", upstream_packages: [ @library.name ])
    stub_pull_request

    Comparison.refresh(@library, 31)

    execution = @library.comparisons.sole.executions.sole
    assert_equal "bundle exec rspec spec/explicit", execution.command
  end

  test "a Go PR dispatches direct consumers ahead of indirect ones while keeping full coverage" do
    go_repo = create(:repository, github_installation: @repository.github_installation, default_branch: "main")
    go_library = create(:library, ecosystem: "go", name: "example.com/lib", manifest_path: "go.mod", repository: go_repo)
    indirect = create(:consumer, :enabled, library: go_library, lockfile: "go.mod", command: "go test ./...", direct: false,
      repository: create(:repository, name: "aaa-indirect", github_installation: @repository.github_installation))
    direct = create(:consumer, :enabled, library: go_library, lockfile: "go.mod", command: "go test ./...", direct: true,
      repository: create(:repository, name: "zzz-direct", github_installation: @repository.github_installation))
    payload = { state: "open", draft: false, mergeable: true, merge_commit_sha: "m" * 40,
      base: { ref: "main", sha: "a" * 40, repo: { id: go_repo.github_id } },
      head: { sha: "b" * 40, repo: { id: go_repo.github_id } } }
    stub_request(:get, "https://api.github.com/repos/#{go_repo.full_name}/pulls/31").to_return_json(body: payload)
    stub_request(:get, "https://api.github.com/repos/#{go_repo.full_name}/commits/#{"m" * 40}")
      .to_return_json(body: { parents: [ { sha: "a" * 40 }, { sha: "b" * 40 } ] })

    Comparison.refresh(go_library, 31)

    enqueued = enqueued_jobs.select { it["job_class"] == "DispatchJob" || it[:job] == DispatchJob }.map do |job|
      arg = (job[:args] || job["arguments"]).sole
      arg.is_a?(Hash) ? GlobalID::Locator.locate(arg["_aj_globalid"]) : arg
    end
    assert_equal [ direct.id, indirect.id ], enqueued.map(&:consumer_id)
  end

  test "a fork PR waits for approval and approval records who approved the exact revision" do
    enrollment = create(:enrollment, producer: @repository, allow_forks: true)
    create(:consumer, :enabled, library: @library, repository: enrollment.app, enrollment:)
    stub_pull_request(head: { sha: "b" * 40, repo: { id: 999 } })

    comparison = Comparison.refresh(@library, 31)
    assert comparison.awaiting_approval?
    assert_empty comparison.executions

    comparison.approve_fork!(users(:one))
    comparison.reload
    assert comparison.running?
    assert_equal users(:one), comparison.fork_approved_by
    assert_equal 1, comparison.executions.count
  end

  test "publishing settles a finished comparison with its internal verdict" do
    @library.create_pending_first_check_count!
    comparison = create(:comparison, library: @library, check_run_id: 7)
    create(:execution, kind: "comparison", comparison:, consumer: create(:consumer, :enabled, library: @library),
      status: "regression", finished_at: Time.current, candidate_sha: comparison.merge_sha)
    stub_request(:patch, %r{/check-runs/7}).to_return_json(body: {})

    comparison.publish!

    assert_equal 1, AnalyticsCounter.where(metric: "first_package_check_completed").sum(:total)
    assert_no_difference "AnalyticsCounter.sum(:total)" do
      comparison.publish!
    end
    assert comparison.reload.completed?
    assert comparison.conclusion_failure?
    assert_equal "failure", comparison.verdict
  end

  test "empty and incomplete checks leave the first package check pending" do
    @library.create_pending_first_check_count!
    stub_request(:patch, %r{/check-runs/7}).to_return_json(body: {})
    consumer = create(:consumer, :enabled, library: @library)
    empty = create(:comparison, library: @library, check_run_id: 7)
    incomplete = create(:comparison, library: @library, check_run_id: 7)
    create(:execution, kind: "comparison", comparison: incomplete, consumer:, candidate_sha: incomplete.merge_sha,
      status: "incomplete", finished_at: Time.current)
    assert_no_difference "AnalyticsCounter.sum(:total)" do
      empty.publish!
      incomplete.publish!
    end
  end

  test "a comparison with a pending execution stays running when published" do
    comparison = create(:comparison, library: @library, check_run_id: 7)
    create(:execution, kind: "comparison", comparison:, consumer: create(:consumer, :enabled, library: @library), candidate_sha: comparison.merge_sha)
    stub_request(:patch, %r{/check-runs/7}).to_return_json(body: {})

    comparison.publish!

    assert comparison.reload.running?
  end

  test "superseding cancels pending executions and clears a fork approval" do
    comparison = create(:comparison, library: @library, fork: true, fork_approved_at: Time.current, fork_approved_by: users(:one))
    execution = create(:execution, kind: "comparison", comparison:, consumer: create(:consumer, :enabled, library: @library), candidate_sha: comparison.merge_sha)

    comparison.supersede!

    assert comparison.reload.superseded?
    assert_nil comparison.fork_approved_at
    assert_equal [ "incomplete", "superseded" ], [ execution.reload.status, execution.reason ]
    assert_equal "cancelled", comparison.verdict
  end

  test "verdicts for a list read running comparisons in one query" do
    running = create(:comparison, library: @library)
    create(:execution, kind: "comparison", comparison: running, consumer: create(:consumer, :enabled, library: @library),
      status: "pass", finished_at: Time.current, candidate_sha: running.merge_sha)
    done = create(:comparison, library: @library, status: "completed", completed_at: Time.current, conclusion: "neutral")

    assert_equal({ running => "success", done => "neutral" }, Comparison.verdicts([ running, done ]))
  end

  private

  def stub_pull_request(**overrides)
    payload = { state: "open", draft: false, mergeable: true, merge_commit_sha: "m" * 40,
      base: { ref: "main", sha: "a" * 40, repo: { id: @repository.github_id } },
      head: { sha: "b" * 40, repo: { id: @repository.github_id } } }.merge(overrides)
    stub_request(:get, "https://api.github.com/repos/#{@repository.full_name}/pulls/31").to_return_json(body: payload)
    stub_request(:get, "https://api.github.com/repos/#{@repository.full_name}/commits/#{"m" * 40}")
      .to_return_json(body: { parents: [ { sha: payload[:base][:sha] }, { sha: payload[:head][:sha] } ] })
  end

  test "open run pages refresh when an execution or the comparison changes" do
    comparison = create(:comparison, library: @library)
    execution = create(:execution, kind: "comparison", comparison:, consumer: create(:consumer, :enabled, library: @library), candidate_sha: comparison.merge_sha)

    assert_turbo_stream_broadcasts(comparison) do
      perform_enqueued_jobs { execution.update!(workflow_run_id: 5) }
    end
  end
end
