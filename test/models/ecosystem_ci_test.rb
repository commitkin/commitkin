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
    comparison = library.trigger_ecosystem_run!(trigger: :manual, ref: "main", mode: "single")
    first_exec = comparison.executions.first
    first_exec.update!(status: :regression, finished_at: Time.current)
    comparison.update!(status: :completed, conclusion: :failure, completed_at: Time.current)

    retried = comparison.retry_failed!
    assert_equal 1, retried.size
    assert_equal 2, retried.first.attempt
    assert_equal suite.id, retried.first.ecosystem_suite_id
    assert comparison.reload.running?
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
    comparison = library.trigger_ecosystem_run!(trigger: :manual, ref: "main")
    comparison.update!(status: :completed, conclusion: :success, completed_at: Time.current)

    stub = stub_request(:post, "https://discord.com/api/webhooks/999/tok").to_return(status: 204, body: "")
    channel.deliver_comparison!(comparison, run_url: "https://app.commitkin.com/runs/#{comparison.id}")
    assert_requested stub
    assert channel.reload.last_notified_at.present?
  end
end
