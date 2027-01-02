require "test_helper"

class EcosystemCITest < ActiveSupport::TestCase
  test "imports commitkin.ecosystem.yml suites and schedule into a library" do
    library = create(:library)
    yaml = <<~YAML
      version: 1
      kind: ecosystem
      name: sample
      producer:
        repo: example/lib
        ecosystem: npm
        default_branch: main
      defaults:
        runtime: "26"
        timeout_minutes: 30
      schedule:
        cron: "0 5 * * 1,3,5"
        mode: single
      suites:
        app-one:
          repo: example/app-one
          branch: main
          test:
            - pnpm test
        app-two:
          repo: example/app-two
          branch: next
          runtime: "24"
          timeout_minutes: 60
          browsers:
            - chromium
          test:
            - test:e2e
    YAML

    result = Library::EcosystemImport.new(library).import_yaml!(yaml)

    assert_equal 2, result[:suites].size
    assert_equal "0 5 * * 1,3,5", result[:schedule].cron
    assert result[:schedule].next_run_at.present?

    two = library.ecosystem_suites.find_by!(name: "app-two")
    assert_equal "24", two.runtime
    assert_equal 60, two.timeout_minutes
    assert_equal [ "chromium" ], two.browsers
    assert_equal [ "test:e2e" ], two.test_commands
  end

  test "imports module-backed ecosystem.yml with multiple schedules" do
    library = create(:library)
    nuxt_yaml = Rails.root.join("ecosystems/nuxt/ecosystem.yml").read

    result = Library::EcosystemImport.new(library).import_yaml!(nuxt_yaml)

    assert_equal 26, result[:suites].size
    assert_equal 2, result[:schedules].size
    assert_equal %w[nuxt-4 nuxt-5-main], result[:schedules].map(&:name).sort
    assert_equal "tests/icon.ts", library.ecosystem_suites.find_by!(name: "icon").config["module"]
  end

  test "dispatches due ecosystem schedules and creates scheduled comparisons" do
    library = create(:library)
    suite = library.ecosystem_suites.create!(name: "downstream-a", repository_full_name: "example/downstream-a", config: { "test" => [ "test" ] })
    stub_revision(library)
    schedule = library.ecosystem_schedules.create!(name: "mwf", cron: "0 5 * * 1,3,5", ref: "main", mode: "single")
    schedule.update_column(:next_run_at, 2.minutes.ago)

    assert_difference -> { library.comparisons.where(trigger: :schedule).count }, 1 do
      assert_equal 1, EcosystemSchedule.dispatch_due!
    end

    schedule.reload
    assert schedule.last_run_at.present?
    assert schedule.next_run_at > Time.current

    comparison = library.comparisons.where(trigger: :schedule).order(:created_at).last
    assert_nil comparison.number
    assert_equal "main", comparison.ref
    assert_equal [ suite.id ], comparison.executions.pluck(:ecosystem_suite_id)
  end

  test "retries failed executions with incremented attempt numbers" do
    library = create(:library)
    suite = library.ecosystem_suites.create!(name: "downstream-b", repository_full_name: "example/downstream-b", config: { "test" => [ "test" ] })
    stub_revision(library)
    comparison = library.trigger_ecosystem_run!(trigger: :manual, ref: "main", mode: "single")
    first_exec = comparison.executions.first
    first_exec.update!(status: :regression, finished_at: Time.current)
    comparison.update!(status: :completed, conclusion: :failure, completed_at: Time.current)

    retried = comparison.retry_failed!
    assert_equal 1, retried.size
    assert_equal 2, retried.first.attempt
    assert_equal suite.id, retried.first.ecosystem_suite_id
    assert comparison.reload.running?
    assert_empty comparison.retry_failed!(execution_id: first_exec.id)
    retried.first.update!(status: :pass, finished_at: Time.current)
    assert_equal "success", comparison.verdict
    assert_equal "success", Comparison.verdicts([ comparison ])[comparison]
    comparison.update!(status: :completed, conclusion: :success, completed_at: Time.current)
    assert_empty comparison.retry_failed!
    assert_empty comparison.retryable_executions
  end

  test "issue_comment handler verifies permissions and anti-injection timestamp before triggering run" do
    library = create(:library)
    repo = library.repository
    library.ecosystem_suites.create!(name: "bits-ui", repository_full_name: "example/bits-ui", config: { "test" => [ "test" ] })

    comment_time = Time.utc(2027, 1, 1, 12, 0, 0)
    base_payload = {
      "action" => "created",
      "installation" => { "id" => repo.github_installation.github_id },
      "repository" => { "id" => repo.github_id },
      "issue" => { "number" => 42, "pull_request" => { "url" => "https://api.github.com/pulls/42" } },
      "comment" => { "id" => 999, "body" => "/ecosystem-ci run bits-ui", "created_at" => comment_time.iso8601, "user" => { "login" => "maintainer" } }
    }

    unavailable = Minitest::Mock.new
    unavailable.expect(:permission_level, nil) { raise Octokit::ServerError }
    Repository.stub(:find_from_webhook, repo) do
      repo.github_installation.stub(:with_rest_client, ->(&blk) { blk.call(unavailable) }) do
        assert_raises(Octokit::ServerError) { GitHub::Webhooks::IssueCommentHandler.handle(base_payload) }
      end
    end

    # 1. Rejects PR pushed after comment creation (anti-injection check).
    api_late_push = Minitest::Mock.new
    api_late_push.expect(:permission_level, { permission: "triage" }, [ repo.full_name, "maintainer" ])
    api_late_push.expect(:create_issue_comment_reaction, true, [ repo.full_name, 999, "+1" ])
    api_late_push.expect(:pull_request, { base: { sha: "a" * 40 }, head: { sha: "b" * 40, ref: "pr-branch", repo: { pushed_at: (comment_time + 10.seconds).iso8601 } } }, [ repo.full_name, 42 ])
    api_late_push.expect(:add_comment, true) { |full_name, num, body| full_name == repo.full_name && num == 42 && body.include?("Security warning") }

    assert_no_difference -> { library.comparisons.count } do
      Repository.stub(:find_from_webhook, repo) do
        repo.github_installation.stub(:with_rest_client, ->(&blk) { blk.call(api_late_push) }) do
          GitHub::Webhooks::IssueCommentHandler.handle(base_payload)
        end
      end
    end
    api_late_push.verify

    # 2. Triggers run pinned to reviewed SHA when pushed_at <= comment_time.
    api_ok = Minitest::Mock.new
    api_ok.expect(:permission_level, { permission: "write" }, [ repo.full_name, "maintainer" ])
    api_ok.expect(:create_issue_comment_reaction, true, [ repo.full_name, 999, "+1" ])
    api_ok.expect(:pull_request, { base: { sha: "a" * 40 }, head: { sha: "b" * 40, ref: "pr-branch", repo: { pushed_at: (comment_time - 30.seconds).iso8601 } } }, [ repo.full_name, 42 ])

    assert_difference -> { library.comparisons.where(trigger: :comment).count }, 1 do
      Repository.stub(:find_from_webhook, repo) do
        repo.github_installation.stub(:with_rest_client, ->(&blk) { blk.call(api_ok) }) do
          GitHub::Webhooks::IssueCommentHandler.handle(base_payload)
        end
      end
    end
    api_ok.verify

    comparison = library.comparisons.where(trigger: :comment).order(:created_at).last
    assert_equal 42, comparison.number
    assert_equal "b" * 40, comparison.head_sha
    assert_equal "maintainer", comparison.triggered_by_login
    assert_equal 1, comparison.executions.count
  end

  test "notification channel validates webhook URL and delivers Discord embed" do
    library = create(:library)
    bad = library.notification_channels.new(name: "bad", webhook_url: "https://example.com/hook")
    refute bad.valid?

    channel = library.notification_channels.create!(name: "discord", webhook_url: "https://discord.com/api/webhooks/999/tok")
    library.ecosystem_suites.create!(name: "app", repository_full_name: "example/app")
    stub_revision(library)
    comparison = library.trigger_ecosystem_run!(trigger: :manual, ref: "main")
    comparison.update!(status: :completed, conclusion: :success, completed_at: Time.current)

    stub = stub_request(:post, "https://discord.com/api/webhooks/999/tok").to_return(status: 204, body: "")
    channel.deliver_comparison!(comparison, run_url: "https://app.commitkin.com/runs/#{comparison.id}")
    assert_requested stub
    assert channel.reload.last_notified_at.present?
  end

  test "producer workflow dispatch, evidence and investigation survive detached cleanup" do
    library = create(:library)
    repo = library.repository
    stub_revision(library)
    suite = library.ecosystem_suites.create!(name: "app", repository_full_name: "example/app")
    comparison = nil
    assert_enqueued_jobs 1, only: DispatchJob do
      comparison = library.trigger_ecosystem_run!
    end
    execution = comparison.executions.sole
    Execution.erase_detached_details!
    assert execution.reload.pending?
    stub_request(:get, "https://api.github.com/repos/#{repo.full_name}/branches/#{repo.default_branch}").to_return_json(body: { commit: { sha: "f" * 40 } })
    stub_request(:post, "https://api.github.com/repos/#{repo.full_name}/actions/workflows/#{Execution::WORKFLOW}/dispatches")
      .with(body: hash_including(ref: repo.default_branch, inputs: { execution: execution.id })).to_return_json(body: { workflow_run_id: 777 })
    execution.dispatch!
    assert_equal 777, execution.workflow_run_id
    claims = { "repository_id" => repo.github_id.to_s, "run_id" => "777", "run_attempt" => "1", "event_name" => "workflow_dispatch",
      "workflow_sha" => "f" * 40, "workflow_ref" => "#{repo.full_name}/.github/workflows/#{Execution::WORKFLOW}@refs/heads/#{repo.default_branch}" }
    assert execution.with_authenticated_workflow(claims) {
      execution.report!("ecosystem_result" => { "suite" => suite.name, "revision" => "e" * 40, "repository" => "example/app", "verdict" => "passed",
        "attempts" => [ { "side" => "candidate", "status" => "passed", "producer" => "b" * 40, "digest" => "digest", "packages" => [ "example" ], "revisions" => "a" * 64 } ] })
    }
    Execution.erase_detached_details!
    assert execution.reload.pass?
    assert_equal "success", comparison.verdict
    visible = Repository.where(id: repo.id)
    investigation = Comparison::Investigation.lookup(visible, run: comparison.id)
    assert_nil investigation.document[:pr]
    assert_equal "app", investigation.document[:consumers].sole[:suite]
    assert_equal "app", investigation.summary_page(page: 1, per_page: 10)[:results].sole[:suite]
  end

  test "automatic checks and distinct comment runs can coexist for a revision" do
    library = create(:library)
    library.ecosystem_suites.create!(name: "app", repository_full_name: "example/app")
    revision = { number: 9, head_sha: "b" * 40, base_sha: "a" * 40 }
    auto = library.comparisons.create!(**revision, trigger: :pull_request, fork: false)
    first = library.trigger_ecosystem_run!(**revision, trigger: :comment, trigger_comment_id: 11)
    assert_equal first, library.trigger_ecosystem_run!(**revision, trigger: :comment, trigger_comment_id: 11)
    library.trigger_ecosystem_run!(**revision, trigger: :comment, trigger_comment_id: 12)
    assert_equal 3, library.comparisons.count
    assert_equal auto, Comparison.current_for(library.repository.full_name).sole
  end

  test "invalid selections and rejected YAML do not create runs" do
    library = create(:library)
    assert_raises(Library::InvalidEcosystemRun) { library.trigger_ecosystem_run! }
    assert_raises(Library::InvalidEcosystemRun) { library.trigger_ecosystem_run!(suite_names: [ "unknown" ]) }
    assert_empty library.comparisons
    [ "x: &a 1\ny: *a", "x: 2027-01-01" ].each do |yaml|
      assert_raises(Library::EcosystemImport::InvalidConfig) { Library::EcosystemImport.new(library).import_yaml!(yaml) }
    end
  end

  test "Vite schedules select bulk suites and preserve the preview variant and baseline" do
    library = create(:library)
    stub_revision(library)
    Library::EcosystemImport.new(library).import_yaml!(Rails.root.join("ecosystems/vite/ecosystem.yml").read)
    run = library.ecosystem_schedules.find_by!(name: "rolldown-preview").trigger!
    assert_equal 29, run.executions.count
    assert_equal "main", run.rolldown_ref
    manual = library.trigger_ecosystem_run!(suite_names: [ "iles" ], mode: "differential")
    assert_equal "a" * 40, manual.base_sha
    assert_equal "b" * 40, manual.head_sha
  end

  test "confirmation requires the same failure and a verified rollback" do
    library = create(:library)
    library.ecosystem_suites.create!(name: "app", repository_full_name: "example/app")
    run = library.trigger_ecosystem_run!(head_sha: "b" * 40, base_sha: "a" * 40, mode: "differential")
    execution = run.executions.sole
    base = { "side" => "base", "status" => "passed", "producer" => run.base_sha, "digest" => "base", "packages" => [ "example" ], "revisions" => "a" * 64 }
    candidate = base.merge("side" => "candidate", "status" => "test_failure", "producer" => run.head_sha, "digest" => "candidate", "phase" => "test", "signature" => "b" * 24)
    result = { "suite" => "app", "revision" => "e" * 40, "repository" => "example/app", "verdict" => "confirmed_regression",
      "attempts" => [ base, candidate, candidate.merge("side" => "repeat"), base.merge("side" => "rollback") ] }
    payload = { "ecosystem_result" => result }
    assert_equal "regression", EcosystemEvidence.new(execution, payload).verdict.first
    result["attempts"][2]["signature"] = "c" * 24
    assert_equal "incomplete", EcosystemEvidence.new(execution, payload).verdict.first
    result["attempts"].pop
    execution.report!(payload)
    assert execution.reload.incomplete?
  end

  test "completion queues independent channel deliveries" do
    library = create(:library)
    library.ecosystem_suites.create!(name: "app", repository_full_name: "example/app")
    2.times do |index|
      library.notification_channels.create!(name: "channel-#{index}", webhook_url: "https://discord.com/api/webhooks/99#{index}/tok")
    end
    run = library.trigger_ecosystem_run!(head_sha: "a" * 40)
    run.executions.sole.finish!("pass")
    installation = run.repository.github_installation
    installation.update!(suspended_at: Time.current)
    assert_enqueued_jobs 2, only: NotifyComparisonJob do
      run.publish!
    end
    library.notification_channels.each { assert_enqueued_with(job: NotifyComparisonJob, args: [ run, it ]) }
  end

  private

  def stub_revision(library)
    library.repository.update!(default_branch: "main")
    repo = library.repository
    stub_github_installation_token(repo.github_installation)
    stub_request(:get, %r{https://api.github.com/repos/#{repo.full_name}/commits/}).to_return_json(body: { sha: "b" * 40, parents: [ { sha: "a" * 40 } ] })
  end
end
