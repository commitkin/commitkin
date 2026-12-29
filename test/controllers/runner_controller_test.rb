require "test_helper"

class RunnerControllerTest < ActionDispatch::IntegrationTest
  setup do
    consumer = create(:consumer, :enabled, library: create(:library, repository: repositories(:one)),
      repository: create(:repository, github_installation: github_installations(:one), default_branch: "main"))
    @execution = create(:execution, consumer:, workflow_run_id: 77, consumer_sha: "c" * 40)
    @claims = { "repository_id" => consumer.repository.github_id.to_s, "run_id" => "77", "run_attempt" => "1",
      "event_name" => "workflow_dispatch", "workflow_sha" => "c" * 40,
      "workflow_ref" => "#{consumer.repository.full_name}/.github/workflows/#{Execution::WORKFLOW}@refs/heads/main" }
  end

  test "a callback without a bearer token is unauthorized" do
    post "/runner/#{@execution.id}/heartbeat"

    assert_response :unauthorized
  end

  test "heartbeats record that the runner is alive" do
    as_runner { post "/runner/#{@execution.id}/heartbeat", headers: auth }

    assert_response :no_content
    assert @execution.reload.heartbeat_at
  end

  test "fetching inputs records the start and the runner version" do
    @execution.stub(:inputs, {}) do
      Execution.stub(:find, @execution) do
        as_runner { post "/runner/#{@execution.id}/inputs", headers: auth.merge("User-Agent" => "commitkin/2.1.0") }
      end
    end

    assert_response :success
    assert_equal "2.1.0", @execution.reload.runner_version
    assert @execution.started_at
  end

  test "a failed run reports its cause" do
    as_runner { post "/runner/#{@execution.id}/result", params: { report: { error: "image_unavailable", detail: "pull access denied" } }, headers: auth, as: :json }

    assert_response :no_content
    assert_equal [ "incomplete", "image_unavailable" ], [ @execution.reload.status, @execution.reason ]
    assert_equal "pull access denied", @execution.evidence["detail"]
  end

  test "a passing run preserves static risk metadata separately from verdict" do
    pass = { artifact: "a" * 64, installed: "a" * 64, dependencies: "b" * 64, status: "pass" }
    risk = { level: "high", score: 11.5, matched_changes: [ "github.com/gdamore/tcell/v3.Screen.SetPointerShape" ] }

    as_runner do
      post "/runner/#{@execution.id}/result",
        params: { report: { base: [ pass ], candidate: [ pass ], static_risk: risk } },
        headers: auth, as: :json
    end

    assert_response :no_content
    assert_equal "pass", @execution.reload.status
    assert_equal "high", @execution.static_risk["level"]
    assert_equal [ "github.com/gdamore/tcell/v3.Screen.SetPointerShape" ], @execution.static_risk["matched_changes"]
  end

  test "an oversized report is rejected" do
    as_runner { post "/runner/#{@execution.id}/result", params: { report: { detail: "x" * 40.kilobytes } }, headers: auth, as: :json }

    assert_response :content_too_large
    assert @execution.reload.pending?
  end

  test "the workflow download is unavailable until the runner is built" do
    RunnerRelease.stub(:digests, {}) { get runner_workflow_path }

    assert_response :service_unavailable
  end

  private

  def auth
    { "Authorization" => "Bearer oidc" }
  end

  def as_runner(&)
    verify = Minitest::Mock.new
    verify.expect(:call, @claims, [ "oidc" ], audience: RunnerController::OIDC_AUDIENCE, cache: Rails.cache)
    GitHubActionsIdentity.stub(:verify, verify, &)
    assert_mock verify
  end
end
