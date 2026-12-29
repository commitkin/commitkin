require "test_helper"

class AppsignalFilterTest < ActionDispatch::IntegrationTest
  PROBE = { "User-Agent" => "AppSignalBot/1.0 (+https://appsignal.com)" }
  MAINTENANCE = [ ExpireExecutionsJob, ResumeErasuresJob, RetryStaleWebhooksJob ]

  test "only the successful marketing homepage probe gets the uptime label" do
    assert_not_called(Appsignal, :set_action) do
      get root_path, headers: PROBE
      assert_response :success
      host! PublicHosts::MARKETING
      get root_path
      assert_response :success
      get root_path, headers: { "User-Agent" => "AnotherBot/1.0" }
      assert_response :success
      get root_path, params: { ref: "visitor" }, headers: PROBE
      assert_response :success
      head root_path, headers: PROBE
      assert_response :success
      get why_path, headers: PROBE
      assert_response :success
      get root_path, headers: PROBE.merge("Accept" => "application/json")
      assert_response :not_acceptable
      host! PublicHosts::APP
      get root_path, headers: PROBE
      assert_redirected_to new_session_path
    end

    host! PublicHosts::MARKETING
    assert_called_with(Appsignal, :set_action, [ "Uptime#homepage" ]) do
      get root_path, headers: PROBE
      assert_response :success
    end
  end

  test "a probe that raises keeps the original action and exception" do
    host! PublicHosts::MARKETING
    assert_not_called(Appsignal, :set_action) do
      stub_any_instance(HomeController) do |controller|
        controller.stub(:show, -> { raise "probe failed" }) do
          error = assert_raises(RuntimeError) { get root_path, headers: PROBE }
          assert_equal "probe failed", error.message
        end
      end
    end
  end

  test "a handled error keeps the probe visible without affecting the next request" do
    host! PublicHosts::MARKETING
    report = ->(*) { Rails.error.report(RuntimeError.new("handled")) }
    assert_not_called(Appsignal, :set_action) do
      ActiveSupport::Notifications.subscribed(report, "start_processing.action_controller") do
        get root_path, headers: PROBE
        assert_response :success
      end
    end
    assert_called_with(Appsignal, :set_action, [ "Uptime#homepage" ]) do
      get root_path, headers: PROBE
    end
  end

  test "a late error report restores the original action after the success callback" do
    host! PublicHosts::MARKETING
    report = ->(*) { Rails.error.report(RuntimeError.new("late")) }
    actions = Minitest::Mock.new
    expect_called_with(actions, [ "Uptime#homepage" ])
    expect_called_with(actions, [ "HomeController#show" ])
    expect_called_with(actions, [ "Maintenance#success" ])
    expect_called_with(actions, [ "RetryStaleWebhooksJob#perform" ])

    Appsignal.stub(:set_action, actions) do
      ActiveSupport::Notifications.subscribed(report, "process_action.action_controller") do
        get root_path, headers: PROBE
        assert_response :success
      end
      ActiveSupport::Notifications.subscribed(report, "perform.active_job") do
        perform_queued(RetryStaleWebhooksJob)
      end
    end
    assert_mock actions
  end

  test "only queued maintenance gets the success label" do
    assert_not_called(Appsignal, :set_action) do
      MAINTENANCE.each(&:perform_now)
      perform_queued(GitHub::WebhookJob, create(:webhook_delivery, processed_at: Time.current))
      perform_queued(SolidQueue::RecurringJob, "WebhookDelivery.prune")
    end
    MAINTENANCE.each do |job|
      assert_called_with(Appsignal, :set_action, [ "Maintenance#success" ]) { perform_queued(job) }
    end
  end

  test "a raised maintenance error propagates without the success label" do
    assert_not_called(Appsignal, :set_action) do
      WebhookDelivery.stub(:retry_stale, -> { raise "retry failed" }) do
        error = assert_raises(RuntimeError) { perform_queued(RetryStaleWebhooksJob) }
        assert_equal "retry failed", error.message
      end
    end
  end

  test "errors reported before perform callbacks keep the job visible" do
    report = ->(*) { Rails.error.report(RuntimeError.new("early")) }
    assert_not_called(Appsignal, :set_action) do
      ActiveSupport::Notifications.subscribed(report, "perform_start.active_job") do
        perform_queued(ExpireExecutionsJob)
      end
    end
    assert_called_with(Appsignal, :set_action, [ "Maintenance#success" ]) do
      perform_queued(ExpireExecutionsJob)
    end
  end

  test "a handled job error is isolated from concurrent and subsequent jobs" do
    reporting_thread = Thread.current
    expire = lambda do
      next unless Thread.current == reporting_thread

      Rails.error.report(RuntimeError.new("handled"))
      Thread.new { perform_queued(ExpireExecutionsJob) }.value
    end
    actions = Minitest::Mock.new
    actions.expect(:call, nil) { |action| Thread.current != reporting_thread && action == "Maintenance#success" }
    Appsignal.stub(:set_action, actions) do
      Execution.stub(:expire_overdue, expire) do
        assert_error_reported(RuntimeError) { perform_queued(ExpireExecutionsJob) }
      end
    end
    assert_mock actions

    assert_called_with(Appsignal, :set_action, [ "Maintenance#success" ]) do
      perform_queued(ExpireExecutionsJob)
    end
  end

  test "AppSignal keeps the health check exclusion and only ignores the configured success labels" do
    assert_equal %w[Rails::HealthController#show Uptime#homepage Maintenance#success Runner#heartbeat], Appsignal.config[:ignore_actions]
    assert Appsignal.config[:enable_rails_error_reporter]
    assert Appsignal.config[:enable_minutely_probes]
  end

  test "the production scheduler keeps maintenance frequencies and queues" do
    tasks = Rails.application.config_for(:recurring, env: :production)
    {
      prune_mcp_credentials: [ PruneMCPCredentialsJob, "every hour at minute 20", "solid_queue_recurring" ],
      prune_cli_device_authorizations: [ PruneCLIDeviceAuthorizationsJob, "every 10 minutes", "solid_queue_recurring" ],
      clear_solid_queue_finished_jobs: [ ClearFinishedJobsJob, "every hour at minute 12", "solid_queue_recurring" ],
      export_daily_analytics: [ ExportDailyAnalyticsJob, "every hour at minute 5", "solid_queue_recurring" ],
      prune_webhooks: [ PruneWebhooksJob, "every day at 3am", "solid_queue_recurring" ],
      expire_executions: [ ExpireExecutionsJob, "*/5 * * * *", "default" ],
      retry_stale_webhooks: [ RetryStaleWebhooksJob, "*/10 * * * *", "solid_queue_recurring" ],
      resume_erasures: [ ResumeErasuresJob, "every 5 minutes", "solid_queue_recurring" ]
    }.each do |key, (job, schedule, queue)|
      task = tasks.fetch(key)
      assert_equal job.name, task.fetch(:class)
      assert_equal schedule, task.fetch(:schedule)
      assert_not task.key?(:queue)
      assert_equal Railtree.queue_name(queue), job.new.queue_name
    end
  end

  private

  def perform_queued(job, *args)
    ActiveJob::Base.execute(job.new(*args).serialize.merge("provider_job_id" => 1))
  end
end
