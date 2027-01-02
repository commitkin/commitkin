require "test_helper"

class DownstreamChecksTest < ActionDispatch::IntegrationTest
  RUNNER_AUTH = { "Authorization" => "Bearer oidc" }

  setup do
    @user = users(:one)
    @producer = repositories(:one)
    @installation = @producer.github_installation
    @app = create(:repository, github_installation: @installation, default_branch: "main")
    @second = create(:repository, github_installation: @installation, default_branch: "main")
    sign_in_as @user
    stub_github_access(@user, repositories: [ @producer, @app, @second ])
    stub_github_organization_membership(@user, @installation.account.login, role: "admin")
    stub_github_installation_token(@installation)
    @base, @head, @merge, @revision = %w[a b c d].map { |char| char * 40 }
    @branch = { commit: { sha: @revision } }
    @pr = { number: 31, state: "open", draft: false, mergeable: true, merge_commit_sha: @merge,
      base: { ref: @producer.default_branch, sha: @base, repo: { id: @producer.github_id } },
      head: { sha: @head, repo: { id: @producer.github_id } } }
  end

  test "two consumers discover, verify, compare and publish a regression on the correct head" do
    post libraries_path, params: { library: { repository_id: @producer.id, ecosystem: "rubygems", name: "billing", manifest_path: "billing.gemspec" } }
    library = @producer.library
    assert_redirected_to library_path(library)
    [ @app, @second ].each_with_index do |repo, index|
      get_api(repo, "branches/main", @branch)
      lock = "GEM\n  remote: https://rubygems.org/\n  specs:\n    billing (1.0)\n\nPLATFORMS\n  ruby\n\nDEPENDENCIES\n" + (index.zero? ? "  billing\n" : "")
      stub_request(:get, api(repo, "git/trees/#{@revision}")).with(query: { recursive: "true" })
        .to_return_json(body: { truncated: false, tree: [ { path: "Gemfile.lock", sha: @base, type: "blob", mode: "100644" } ] })
      get_api(repo, "git/blobs/#{@base}", { content: Base64.strict_encode64(lock) })
      DiscoveryJob.perform_now(repo)
      consumer = library.consumers.find_by!(repository: repo)
      assert_equal index.zero?, consumer.direct?
      get_api(@producer, "branches/main", @branch)
      post consumer_verification_path(consumer), params: { consumer: { command: "bundle exec rspec" } }
      assert_redirected_to consumer_path(consumer)
      execution = consumer.executions.sole
      dispatch(execution, 100 + index)
      report(execution, "base" => [ attempt ], "candidate" => [ attempt ])
      assert_equal "enabled", consumer.reload.state
    end

    get_api(@producer, "pulls/31", @pr)
    get_api(@producer, "commits/#{@merge}", { parents: [ { sha: @base }, { sha: @head } ] })
    delivery = create(:webhook_delivery, event: "pull_request", action: "opened",
      payload: { action: "opened", number: 31, installation: { id: @installation.github_id }, repository: { id: @producer.github_id } })
    assert_enqueued_with(job: PullRequestCheckJob, args: [ library, 31 ]) { GitHub::WebhookJob.perform_now(delivery) }
    assert_no_enqueued_jobs { GitHub::WebhookJob.perform_now(delivery) }
    2.times { PullRequestCheckJob.perform_now(library, 31) }
    run = library.comparisons.sole
    assert_equal 2, run.executions.size
    reads = stub_request(:get, %r{/commits/#{@head}/check-runs}).to_return_json(body: { check_runs: [] })
    create = stub_request(:post, api(@producer, "check-runs")).with(body: hash_including(head_sha: @head, status: "in_progress", external_id: run.id)).to_return_json(body: { id: 77 })
    PublishCheckJob.perform_now(run)
    assert_requested reads
    assert_requested create
    run.executions.order(:id).each_with_index do |execution, index|
      dispatch(execution, 300 + index)
      right = index.zero? ? [ attempt("broken test") ] : [ attempt ]
      report(execution, "base" => [ attempt ], "candidate" => right, "retries" => { "base" => "missing_result" })
    end
    published = stub_request(:patch, api(@producer, "check-runs/77")).with(body: hash_including(conclusion: "failure")).to_return_json(body: { id: 77 })
    PublishCheckJob.perform_now(run)
    assert_requested published
    get comparison_path(run)
    assert_response :success
    assert_select "pre", /broken test/
    assert_select "h4", I18n.t("checks.sides.base")
    assert_select "p", I18n.t("comparisons.show.retry", reason: I18n.t("reasons.missing_result"))
    assert_select "h4:contains('#{I18n.t("checks.sides.candidate")}') + ol .badge--fail", count: 1
    assert_select "section[aria-labelledby=results] article", count: 2
    hidden = run.executions.find_by!(status: "regression").consumer.repository
    stub_github_access(@user, repositories: [ @producer, *[ @app, @second ].excluding(hidden) ])
    get comparison_path(run)
    assert_response :success
    assert_select "section[aria-labelledby=results] article", count: 1
    assert_select "section[aria-labelledby=results] article pre", count: 0
    assert_select "section[aria-labelledby=investigate] code", count: 1
    assert_not_includes response.body, "broken test"
    assert_no_match hidden.name, response.body
  end

  test "a retry with no completed candidate shows the reason without a test outcome" do
    library = create(:library, repository: @producer)
    consumer = create(:consumer, :enabled, library:, repository: @app)
    comparison = create(:comparison, library:)
    execution = create(:execution, consumer:, comparison:, kind: :comparison)
    execution.report!("base" => [ attempt.stringify_keys ], "error" => "test_timeout", "retries" => { "candidate" => "missing_result" })

    get comparison_path(comparison)

    assert_response :success
    assert_select "h4", text: I18n.t("checks.sides.candidate")
    assert_select "p", text: I18n.t("comparisons.show.retry", reason: I18n.t("reasons.missing_result"))
    assert_select "ol.attempts", count: 1
    assert_select "ol.attempts .badge--pass", count: 1
    assert_select "p", text: I18n.t("reasons.test_timeout")
  end

  test "Go comparison details distinguish required and selected versions and show the downstream compiler failure" do
    library = create(:library, repository: @producer, ecosystem: "go", name: "example.org/prices/v3", manifest_path: "go.mod")
    consumer = create(:consumer, :enabled, library:, repository: @app, lockfile: "api/go.mod", locked_version: "v3.1.0", command: "go test ./...")
    comparison = create(:comparison, library:)
    execution = create(:execution, consumer:, comparison:, kind: :comparison)
    failure = "Downstream build failed · example.org/shop · ./cart.go:12:4: undefined: prices.Total"
    base = attempt.stringify_keys.merge("selected_version" => "v3.2.0")
    candidate = attempt(failure).stringify_keys.merge("selected_version" => "v3.2.0")
    execution.report!("base" => [ base ], "candidate" => [ candidate, candidate ])
    assert_predicate execution.reload, :regression?
    get comparison_path(comparison)
    assert_response :success
    assert_select "p", /Required module v3.1.0/
    assert_select "p", /Go selected v3.2.0/
    assert_select "pre", /undefined: prices.Total/
  end

  test "Rust comparison details show the crate version Cargo selected on each side" do
    library = create(:library, repository: @producer, ecosystem: "rust", manifest_path: "Cargo.toml")
    consumer = create(:consumer, :enabled, library:, repository: @app, command: "cargo test")
    comparison = create(:comparison, library:)
    base = attempt.stringify_keys.merge("selected_version" => "1.2.0")
    candidate = attempt.stringify_keys.merge("selected_version" => "1.3.0")
    create(:execution, consumer:, comparison:, kind: :comparison, evidence: { "base" => [ base ], "candidate" => [ candidate ] })
    get comparison_path(comparison)
    assert_response :success
    assert_select "h4:contains('#{I18n.t("checks.sides.base")}') + p.meta", I18n.t("comparisons.show.rust_selected", version: "1.2.0")
    assert_select "h4:contains('#{I18n.t("checks.sides.candidate")}') + p.meta", I18n.t("comparisons.show.rust_selected", version: "1.3.0")
  end

  test "superseded heads, forked PRs and revoked consumer access cannot submit a result" do
    library = create(:library, repository: @producer)
    consumer = create(:consumer, :enabled, library:, repository: @app)
    get_api(@producer, "pulls/31", @pr)
    get_api(@producer, "commits/#{@merge}", { parents: [ { sha: @base }, { sha: @head } ] })
    PullRequestCheckJob.perform_now(library, 31)
    run = library.comparisons.sole
    execution = run.executions.sole
    @pr[:head][:repo][:id] = 999
    get_api(@producer, "pulls/31", @pr)
    PullRequestCheckJob.perform_now(library, 31)
    assert_equal "cancelled", run.reload.verdict
    assert_not execution.reload.available?
    assert_no_difference "Comparison.count" do
      PullRequestCheckJob.perform_now(library, 31)
    end
    @app.destroy!
    assert_nil execution.reload.consumer
    assert_not Consumer.exists?(consumer.id)
  end

  test "member cannot register a library and invisible repositories cannot be selected" do
    stub_github_organization_membership(@user, @installation.account.login, role: "member")
    assert_no_difference "Library.count" do
      post libraries_path, params: { library: { repository_id: @producer.id, name: "data", manifest_path: "data.gemspec" } }
    end
    assert_redirected_to libraries_path
    assert_equal I18n.t("access.denied"), flash[:alert]

    assert_no_difference "Library.count" do
      post libraries_path, params: { library: { repository_id: repositories(:two).id, name: "data", manifest_path: "data.gemspec" } }
    end
    assert_response :not_found
  end

  test "an empty or dry run command never starts consumer verification" do
    library = create(:library, repository: @producer)
    consumer = create(:consumer, library:, repository: @app)
    [ "", "bundle exec rspec --dry-run" ].each do |command|
      assert_no_difference "Execution.count" do
        post consumer_verification_path(consumer), params: { consumer: { command: command } }
      end
      assert_response :unprocessable_content
      assert_select "input#consumer_command[aria-invalid=true]"
      assert_equal "discovered", consumer.reload.state
    end
  end

  test "a conflicting PR is neutral and a closed PR cancels it" do
    library = create(:library, repository: @producer)
    @pr[:mergeable] = false
    get_api(@producer, "pulls/31", @pr)
    PullRequestCheckJob.perform_now(library, 31)
    run = library.comparisons.sole
    assert_equal "neutral", run.verdict
    assert_empty run.executions
    @pr[:state] = "closed"
    get_api(@producer, "pulls/31", @pr)
    PullRequestCheckJob.perform_now(library, 31)
    assert_equal "cancelled", run.reload.verdict
  end

  test "reopening the same revision dispatches fresh executions only for currently enabled consumers" do
    library = create(:library, repository: @producer)
    consumer = create(:consumer, :enabled, library: library, repository: @app)
    removed = create(:consumer, :enabled, library: library, repository: @second)
    get_api(@producer, "pulls/31", @pr)
    get_api(@producer, "commits/#{@merge}", { parents: [ { sha: @base }, { sha: @head } ] })
    get_api(@app, "branches/main", @branch)
    PullRequestCheckJob.perform_now(library, 31)
    run = library.comparisons.sole
    previous = run.executions.find_by!(consumer: consumer)
    dispatch(previous, 501)

    get_api(@producer, "pulls/31", @pr.merge(state: "closed"))
    PullRequestCheckJob.perform_now(library, 31)
    assert_equal "cancelled", run.reload.verdict
    removed.disable!
    get_api(@producer, "pulls/31", @pr)
    assert_enqueued_jobs 1, only: DispatchJob do
      2.times { PullRequestCheckJob.perform_now(library, 31) }
    end
    replacement = run.executions.sole
    assert_equal consumer, replacement.consumer
    assert_not_equal previous.id, replacement.id
    GitHubActionsIdentity.stub(:verify, identity(previous)) do
      post "/runner/#{previous.id}/result", params: { report: { base: [ attempt ], candidate: [ attempt ] } }, headers: RUNNER_AUTH, as: :json
      assert_response :not_found
    end
    assert_equal "pending", replacement.reload.status
  end

  test "a new push replaces the prior comparison and a fixed candidate goes green" do
    library = create(:library, repository: @producer)
    consumer = create(:consumer, :enabled, library:, repository: @app)
    get_api(@app, "branches/main", @branch)
    get_api(@producer, "pulls/31", @pr)
    get_api(@producer, "commits/#{@merge}", { parents: [ { sha: @base }, { sha: @head } ] })
    PullRequestCheckJob.perform_now(library, 31)
    previous = library.comparisons.sole
    dispatch(previous.executions.sole, 543)
    @pr[:head][:sha] = "e" * 40
    @pr[:merge_commit_sha] = "f" * 40
    get_api(@producer, "pulls/31", @pr)
    get_api(@producer, "commits/#{@pr[:merge_commit_sha]}", { parents: [ { sha: @base }, { sha: @pr[:head][:sha] } ] })
    PullRequestCheckJob.perform_now(library, 31)
    assert_equal "cancelled", previous.reload.verdict
    assert_not previous.executions.sole.available?
    newer = library.comparisons.find_by!(head_sha: @pr[:head][:sha])
    execution = newer.executions.sole
    dispatch(execution, 544)
    report(execution, "base" => [ attempt ], "candidate" => [ attempt ])
    assert_equal "success", newer.verdict
    consumer.disable!
    assert_equal "discovered", consumer.reload.state
  end

  test "downloaded workflow verifies the pinned Go binary before running the check" do
    digest = "b" * 64
    RunnerRelease.stub(:digests, { "linux-amd64" => digest }) { get runner_workflow_path }
    assert_response :success
    assert_includes response.headers["Content-Disposition"], Execution::WORKFLOW
    assert_includes response.body, digest
    assert_includes response.body, "./commitkin ci"
    assert_includes response.body, "sha256sum --check"
    assert_no_match(/BINARY_DIGEST|COMMITKIN_ORIGIN/, response.body)
  end

  test "runner grants only the three frozen archives and revocation stops callbacks" do
    library = create(:library, repository: @producer)
    consumer = create(:consumer, :enabled, library:, repository: @app)
    get_api(@app, "branches/main", @branch)
    get_api(@producer, "pulls/31", @pr)
    get_api(@producer, "commits/#{@merge}", { parents: [ { sha: @base }, { sha: @head } ] })
    PullRequestCheckJob.perform_now(library, 31)
    execution = consumer.executions.sole
    dispatch(execution, 777)
    urls = { "base" => [ @producer, @base ], "candidate" => [ @producer, @merge ], "consumer" => [ @app, @revision ] }.transform_values do |repo, sha|
      location = "https://codeload.github.com/#{repo.full_name}/legacy.tar.gz/#{sha}"
      stub_request(:head, api(repo, "tarball/#{sha}")).to_return(status: 302, headers: { "Location" => location })
      location
    end
    GitHubActionsIdentity.stub(:verify, identity(execution)) do
      post "/runner/#{execution.id}/inputs", headers: RUNNER_AUTH, as: :json
      assert_response :success
      assert_equal urls, response.parsed_body.slice(*urls.keys)
      assert_equal [ "rubygems", library.name, library.manifest_path ], response.parsed_body.values_at("ecosystem", "package", "manifest")
      assert_equal "no-store", response.headers["Cache-Control"]
      @app.update!(archived: true)
      post "/runner/#{execution.id}/heartbeat", headers: RUNNER_AUTH, as: :json
      assert_response :forbidden
      post "/runner/#{execution.id}/inputs", headers: RUNNER_AUTH, as: :json
      assert_response :forbidden
    end
    execution.report!({ "base" => [ attempt.stringify_keys ], "candidate" => [ attempt.stringify_keys ] })
    assert_equal "incomplete", execution.reload.status
    assert_equal "coverage_changed", execution.reason
    assert_empty execution.evidence
  end

  test "producer suite dispatch provides pinned source and handles a single failed retry" do
    library = create(:library, repository: @producer, ecosystem: "npm", manifest_path: "package.json")
    library.ecosystem_suites.create!(name: "app", repository_full_name: "example/app", config: { "adapter" => "vite", "module" => "tests/app.ts" })
    get_api(@producer, "branches/main", @branch)
    run = library.trigger_ecosystem_run!(head_sha: @head)
    execution = run.executions.sole
    dispatch(execution, 778)
    [ @revision, @head ].each do |sha|
      location = "https://codeload.github.com/#{@producer.full_name}/legacy.tar.gz/#{sha}"
      stub_request(:head, api(@producer, "tarball/#{sha}")).to_return(status: 302, headers: { "Location" => location })
    end
    GitHubActionsIdentity.stub(:verify, identity(execution)) do
      post "/runner/#{execution.id}/inputs", headers: RUNNER_AUTH, as: :json
      assert_response :success
      input = response.parsed_body.fetch("ecosystem_run")
      assert_equal "app", input["suite"]
      assert input["candidate"].end_with?(@head)
      assert input["snapshot"].end_with?(@revision)
      assert_nil input["base"]
    end

    report(execution, ecosystem_result: { suite: "app", repository: "example/app", revision: "e" * 40, verdict: "test_failure",
      attempts: [ { side: "candidate", status: "test_failure", producer: @head, digest: "snapshot", packages: [ "vite" ], revisions: "a" * 64 } ] })
    assert execution.reload.observed_failure?
    assert_equal "failure", run.verdict
    run.update!(status: :completed, conclusion: :failure, completed_at: Time.current)
    get comparison_path(run)
    assert_response :success
    assert_select "form[action=?]", comparison_retry_path(run)
    assert_select "body", /Failed without a confirmed regression/
    assert_select "a[href=?]", "https://github.com/#{@producer.full_name}/actions/runs/778"
    assert_enqueued_jobs 1, only: DispatchJob do
      post comparison_retry_path(run), params: { execution_id: execution.id }
    end
    assert_redirected_to comparison_path(run)
    assert run.reload.running?
    assert_nil run.conclusion
    assert_nil run.completed_at
    assert_no_difference("Execution.count") { post comparison_retry_path(run), params: { execution_id: execution.id } }
    get comparison_path(run)
    assert_select "form[action=?]", comparison_retry_path(run), count: 0
  end

  private

  def api(repo, path)
    "https://api.github.com/repos/#{repo.full_name}/#{path}"
  end

  def get_api(repo, path, body)
    stub_request(:get, api(repo, path)).to_return_json(body: body)
  end

  def dispatch(execution, id)
    repo = execution.consumer ? execution.consumer.repository : execution.ecosystem_suite.repository
    stub_request(:post, api(repo, "actions/workflows/#{Execution::WORKFLOW}/dispatches"))
      .with(headers: { "X-GitHub-Api-Version" => "2026-03-10" }, body: { ref: "main", inputs: { execution: execution.id } })
      .to_return_json(body: { workflow_run_id: id })
    DispatchJob.perform_now(execution)
    assert_equal id, execution.reload.workflow_run_id
  end

  def identity(execution)
    repo = execution.consumer ? execution.consumer.repository : execution.ecosystem_suite.repository
    { "repository_id" => repo.github_id.to_s, "run_id" => execution.workflow_run_id.to_s, "run_attempt" => "1",
      "event_name" => "workflow_dispatch", "workflow_sha" => @revision,
      "workflow_ref" => "#{repo.full_name}/.github/workflows/#{Execution::WORKFLOW}@refs/heads/main" }
  end

  def report(execution, payload)
    claims = identity(execution)
    GitHubActionsIdentity.stub(:verify, claims.merge("workflow_sha" => @base)) do
      post "/runner/#{execution.id}/result", params: { report: payload }, headers: RUNNER_AUTH, as: :json
      assert_response :forbidden
    end
    GitHubActionsIdentity.stub(:verify, claims) do
      post "/runner/#{execution.id}/result", params: { report: payload }, headers: RUNNER_AUTH, as: :json
      assert_response :no_content
    end
  end

  def attempt(failure = nil)
    { artifact: "f" * 64, installed: "f" * 64, dependencies: "d" * 64, status: failure ? "fail" : "pass", failure: failure }.compact
  end
end
