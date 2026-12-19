require "test_helper"

class EnrollmentsTest < ActionDispatch::IntegrationTest
  RUNNER_AUTH = { "Authorization" => "Bearer oidc" }

  setup do
    @producer = repositories(:one)
    @library = create(:library, repository: @producer, name: "billing")
    @maintainer = users(:one)
    @owner = users(:two)
    installation = personal_installation(@owner)
    @app = create(:repository, private: true, name: "secret-ledger", default_branch: "main", github_installation: installation)
    stub_github_access(@owner, repositories: [ @app ])
    stub_github_access(@maintainer, repositories: [ @producer ])
    stub_github_organization_membership(@maintainer, @producer.owner, role: "admin")
    [ @app, @producer ].each do |repo|
      stub_request(:post, "https://api.github.com/app/installations/#{repo.github_installation.github_id}/access_tokens")
        .to_return_json(body: { token: "installation-#{repo.id}" })
    end
    public_lookup(@producer)
    repository_lookup(@app, "private")
    @base, @head, @merge, @revision = %w[a b c d].map { |v| v * 40 }
  end

  test "a private personal app requests a public producer, verifies its lockfile and keeps its result private" do
    request_testing
    assert_not @enrollment.active?
    get enrollment_path(@enrollment)
    assert_select "option", @app.full_name

    sign_in_as @maintainer
    get enrollment_path(@enrollment)
    assert_response :success
    assert_includes response.body, @app.owner
    assert_not_includes response.body, @app.name
    post enrollment_producer_approval_path(@enrollment)
    assert_redirected_to enrollment_path(@enrollment)
    assert @enrollment.reload.active?
    stub_lockfile
    DiscoveryJob.perform_now(@app)
    consumer = @enrollment.consumers.sole
    assert_equal "apps/Gemfile.lock", consumer.lockfile
    sign_in_as @owner
    get enrollment_path(@enrollment)
    assert_select "a[href=?]", consumer_path(consumer)
    branch(@producer, @base)
    post consumer_verification_path(consumer), params: { consumer: { command: "bundle exec rspec spec/secret" } }
    assert_redirected_to consumer_path(consumer)
    verification = consumer.executions.sole
    verification.report!({ "base" => [ attempt ], "candidate" => [ attempt ] })
    assert_equal "enabled", consumer.reload.state

    pull_request(fork: false)
    Comparison.refresh(@library, 31)
    run = @library.comparisons.sole
    execution = run.executions.sole
    branch(@app, @revision)
    stub_request(:post, repo_url(@app, "actions/workflows/#{Execution::WORKFLOW}/dispatches"))
      .with(headers: auth(@app)).to_return_json(body: { workflow_run_id: 733 })
    execution.dispatch!
    claims = { "repository_id" => @app.github_id.to_s, "run_id" => "733", "event_name" => "workflow_dispatch",
      "run_attempt" => "1", "workflow_sha" => @revision,
      "workflow_ref" => "#{@app.full_name}/.github/workflows/#{Execution::WORKFLOW}@refs/heads/main" }
    [ [ @producer, @base ], [ @producer, @merge ], [ @app, @revision ] ].each do |repo, sha|
      stub_request(:head, repo_url(repo, "tarball/#{sha}")).with(headers: auth(repo))
        .to_return(status: 302, headers: { "Location" => "https://codeload.github.com/#{repo.full_name}/#{sha}" })
    end
    GitHubActionsIdentity.stub(:verify, claims.merge("repository_id" => @producer.github_id.to_s)) do
      post "/runner/#{execution.id}/inputs", headers: RUNNER_AUTH
      assert_response :forbidden
    end
    GitHubActionsIdentity.stub(:verify, claims) do
      post "/runner/#{execution.id}/inputs", headers: RUNNER_AUTH
      assert_response :success
      assert_includes response.parsed_body.fetch("consumer"), @app.full_name
      post "/runner/#{execution.id}/result", params: { report: { base: [ attempt ], candidate: [ attempt("secret assertion") ] * 2 } }, headers: RUNNER_AUTH, as: :json
      assert_response :no_content
    end
    get comparison_path(run)
    assert_select "pre", "secret assertion"

    sign_in_as @maintainer
    get comparison_path(run)
    assert_response :success
    assert_includes response.body, private_regression
    [ @app.name, @app.owner, "secret assertion", @revision, "spec/secret", "actions/runs/733" ].each { |secret| assert_not_includes response.body, secret }
    get "/api/cli/consumers", params: { producer: @producer.full_name }, headers: { "Authorization" => "Bearer #{@maintainer.rotate_cli_token!}" }
    assert_empty response.parsed_body.fetch("consumers")

    get "/api/cli/investigations", params: { run: run.id }, headers: { "Authorization" => "Bearer #{@maintainer.rotate_cli_token!}" }
    assert_response :success
    assert_equal({ "regression" => 1 }, response.parsed_body.fetch("private_counts"))
    assert_empty response.parsed_body.fetch("consumers")
    [ @app.name, @app.owner, "secret assertion", @revision, "spec/secret", "actions/runs/733", execution.id ].each { |secret| assert_not_includes response.body, secret }
    token = @owner.rotate_cli_token!
    [ { run: run.id }, { producer: @producer.full_name, number: run.number } ].each do |selector|
      get "/api/cli/investigations", params: selector, headers: { "Authorization" => "Bearer #{token}" }
      assert_response :success
      assert_equal "secret assertion", response.parsed_body.fetch("consumers").sole.dig("candidate", 0, "failure")
    end

    run.update!(advisory_check_run_id: 91, check_run_id: 92)
    stub_request(:patch, repo_url(@producer, "check-runs/92")).with(body: hash_including(conclusion: "neutral")).to_return_json(body: {})
    advisory = stub_request(:patch, repo_url(@producer, "check-runs/91")).with do |req|
      check = JSON.parse(req.body)
      check["conclusion"] == "neutral" && check.dig("output", "summary").start_with?("#{private_regression}\n\n#{I18n.t("checks.advisory_scope")}") &&
        check.dig("output", "summary").include?("commitkin investigate --run #{run.id}") && !req.body.include?("secret assertion")
    end.to_return_json(body: {})
    run.publish!
    assert_requested advisory
    sign_out
    get comparison_path(run)
    assert_redirected_to new_session_path
  end

  test "owner invitation binds to the recipient and fork approval binds to the exact PR revision" do
    sign_in_as @maintainer
    stub_request(:get, "https://api.github.com/users/#{@app.owner}").to_return_json(body: { id: @owner.github_id, login: @app.owner, type: "User" })
    post enrollments_path, params: { side: "producer", repository_id: @producer.id, target: @app.owner }
    enrollment = Enrollment.sole
    assert_nil enrollment.consumer_github_id
    patch enrollment_consent_path(enrollment), params: { repository_id: @producer.id, lockfile: "Gemfile.lock", allow_forks: "0" }
    assert_response :not_found
    sign_in_as @owner
    patch enrollment_consent_path(enrollment), params: { repository_id: @app.id, lockfile: "Gemfile.lock", allow_forks: "1" }
    assert_redirected_to enrollment_path(enrollment)
    assert enrollment.reload.active?
    consumer = enabled_consumer(enrollment, @app)
    pull_request(fork: true)
    Comparison.refresh(@library, 31)
    run = @library.comparisons.sole
    assert_empty run.executions
    stub_request(:get, %r{/commits/#{@merge}/check-runs}).to_return_json(body: { check_runs: [] })
    published = stub_request(:post, repo_url(@producer, "check-runs")).with(body: hash_including(
      name: Comparison::ADVISORY_NAME, head_sha: @merge, conclusion: "neutral")).to_return_json(body: { id: 91 })
    run.publish!
    assert_requested published
    post comparison_approval_path(run)
    assert_response :not_found
    sign_in_as @maintainer
    2.times { post comparison_approval_path(run) }
    assert_equal consumer, run.executions.sole.consumer
    assert run.reload.fork_approved_at?
    @head = "e" * 40
    pull_request(fork: true)
    post comparison_approval_path(run)
    assert_equal "superseded", run.reload.status
    next_run = @library.comparisons.find_by!(head_sha: @head)
    assert_empty next_run.executions
    assert_nil next_run.fork_approved_at
    post comparison_approval_path(next_run)
    execution = next_run.executions.sole
    delete enrollment_path(enrollment), params: { side: "producer" }
    assert_redirected_to enrollments_path
    assert_not execution.reload.available?
    assert_equal "incomplete", execution.status
  end

  test "returning a fork to ready on the same revision requires fresh approval" do
    enrollment = create(:enrollment, producer: @producer, app: @app, allow_forks: true)
    enabled_consumer(enrollment, @app)
    sign_in_as @maintainer
    pull_request(fork: true)
    Comparison.refresh(@library, 31)
    run = @library.comparisons.sole
    post comparison_approval_path(run)
    previous = run.executions.sole

    pull_request(fork: true, draft: true)
    Comparison.refresh(@library, 31)
    pull_request(fork: true)
    assert_no_enqueued_jobs only: DispatchJob do
      Comparison.refresh(@library, 31)
    end
    assert_nil run.reload.fork_approved_at
    assert_empty run.executions
    assert_enqueued_jobs 1, only: DispatchJob do
      2.times { post comparison_approval_path(run) }
    end
    assert_not_equal previous.id, run.executions.reload.sole.id
  end

  test "public app evidence, reconsent after privatization and transfer" do
    @app.update!(private: false)
    public_lookup(@app)
    sign_in_as @maintainer
    post enrollments_path, params: { side: "producer", repository_id: @producer.id, target: @app.full_name }
    enrollment = Enrollment.sole
    sign_in_as @owner
    patch enrollment_consent_path(enrollment), params: { repository_id: @app.id, lockfile: "Gemfile.lock", allow_forks: "0" }
    assert enrollment.reload.active?
    consumer = enabled_consumer(enrollment, @app)
    pull_request(fork: true)
    Comparison.refresh(@library, 31)
    assert_empty @library.comparisons
    pull_request(fork: false)
    Comparison.refresh(@library, 31)
    run = @library.comparisons.sole
    execution = run.executions.sole
    execution.update!(consumer_sha: @revision, workflow_run_id: 123)
    execution.report!({ "base" => [ attempt ], "candidate" => [ attempt ] })
    assert_includes Comparison::CheckOutput.new(run, fresh: true).advisory_summary, "#{@app.full_name}/actions/runs/123"
    assert_includes Comparison::CheckOutput.new(run, fresh: true).advisory_summary, @revision.first(10)
    payload = { id: @app.github_id, name: @app.name, private: true, default_branch: "main" }
    repository_lookup(@app, "private")
    get "/api/cli/investigations", params: { run: run.id }, headers: { "Authorization" => "Bearer #{@maintainer.rotate_cli_token!}" }
    assert_response :success
    assert_not_includes response.body, @app.name
    assert_not_includes Comparison::CheckOutput.new(run, fresh: true).advisory_summary, @app.name, "hide the app even before its visibility webhook arrives"
    clear_enqueued_jobs
    Repository.upsert_from_payload!(payload, @app.github_installation)
    assert_enqueued_with(job: PublishCheckJob, args: [ run ])
    assert_nil enrollment.reload.consented_visibility
    assert_not Consumer.exists?(consumer.id)
    assert_not_includes Comparison::CheckOutput.new(run, fresh: true).advisory_summary, @app.name
    patch enrollment_consent_path(enrollment), params: { repository_id: @app.id, lockfile: "Gemfile.lock", allow_forks: "0" }
    assert enrollment.reload.consented_private?
    Repository.upsert_from_payload!(payload, create(:github_installation))
    assert_not Enrollment.exists?(enrollment.id)
  end

  test "consumer discovery shares only enabled public enrollments outside the caller's app access" do
    public_app = create(:repository, default_branch: "main")
    stub_github_installation_token(public_app.github_installation)
    public_lookup(public_app)
    [ @app, public_app ].each do |app|
      enrollment = create(:enrollment, producer: @producer, app:)
      create(:consumer, library: @library, repository: app, enrollment:)
    end
    headers = { "Authorization" => "Bearer #{@maintainer.rotate_cli_token!}" }
    params = { producer: @producer.full_name, include_gaps: true }
    get("/api/cli/consumers", params:, headers:)
    assert_response :success
    assert_empty response.parsed_body.fetch("consumers")
    assert_empty response.parsed_body.fetch("gaps")

    @library.consumers.each { it.update!(state: :enabled, configuration_key: SecureRandom.uuid, command: "bundle exec rspec") }
    get("/api/cli/consumers", params:, headers:)
    assert_equal [ public_app.full_name ], response.parsed_body.fetch("consumers").pluck("repository")
    assert_empty response.parsed_body.fetch("gaps")
    assert_not_includes response.body, @app.name

    get("/api/cli/consumers", params: params.merge(consumer: @app.full_name), headers:)
    assert_empty response.parsed_body.fetch("consumers")
    assert_empty response.parsed_body.fetch("gaps")

    repository_lookup(public_app, "private")
    get("/api/cli/consumers", params:, headers:)
    assert_empty response.parsed_body.fetch("consumers")
    assert_empty response.parsed_body.fetch("gaps")
  end

  test "a mixed check publishes public evidence and counts private results without changing the internal verdict" do
    request_testing
    @enrollment.approve_producer!(@producer, by: @maintainer)
    enabled_consumer(@enrollment, @app)
    public_app = create(:repository, default_branch: "main")
    stub_github_installation_token(public_app.github_installation)
    public_lookup(public_app)
    public_enrollment = Enrollment.request!(public_app, @producer.full_name, by: @owner, lockfile: "Gemfile.lock", allow_forks: false)
    public_enrollment.approve_producer!(@producer, by: @maintainer)
    enabled_consumer(public_enrollment, public_app)
    internal = create(:repository, github_installation: @producer.github_installation)
    create(:consumer, :enabled, library: @library, repository: internal)
    pull_request(fork: false)
    Comparison.refresh(@library, 31)
    run = @library.comparisons.sole
    run.executions.each do |execution|
      right = execution.consumer.repository == @app ? [ attempt("internal text") ] * 2 : [ attempt ]
      execution.report!("base" => [ attempt ], "candidate" => right, "retries" => { "base" => "test_timeout" })
    end
    assert_equal "success", run.verdict
    get comparison_path(run)
    assert_response :success
    sign_in_as @maintainer
    get library_path(@library)
    assert_select "li:has(a[href=?]) .badge--pass", comparison_path(run), text: I18n.t("checks.conclusions.success")
    summary = Comparison::CheckOutput.new(run, fresh: true).advisory_summary
    assert_includes summary, private_regression
    assert_includes summary, public_app.full_name
    assert_includes summary, "#{I18n.t("checks.sides.candidate")} #{I18n.t("test_outcomes.pass")}"
    [ @app.name, @app.owner, "internal text", internal.full_name ].each { |hidden| assert_not_includes summary, hidden }
    get "/api/cli/consumers", params: { producer: @producer.full_name }, headers: { "Authorization" => "Bearer #{@maintainer.rotate_cli_token!}" }
    assert_equal [ public_app.full_name ], response.parsed_body.fetch("consumers").pluck("repository")
    get "/api/cli/investigations", params: { run: run.id }, headers: { "Authorization" => "Bearer #{@maintainer.rotate_cli_token!}" }
    entry = response.parsed_body.fetch("consumers").sole
    assert_equal public_app.full_name, entry["repository"]
    assert_includes entry["missing"], "restricted_diagnostics"
    assert_empty entry.slice("package_inputs", "reproduce", "retries")
    assert_equal [ { "status" => "pass" } ], entry["base"]
    assert_not_includes response.body, "internal text"
  end

  test "a duplicate request and an owner invitation resolve to one enrollment, and a missing dependency cannot enable it" do
    request_testing
    request_testing
    stub_request(:get, "https://api.github.com/users/#{@app.owner}").to_return_json(body: { id: @owner.github_id, login: @app.owner, type: "User" })
    invitation = Enrollment.invite!(@library, @app.owner, by: @maintainer)
    patch enrollment_consent_path(invitation), params: { repository_id: @app.id, lockfile: "apps/Gemfile.lock", allow_forks: "0" }
    assert_redirected_to enrollment_path(@enrollment)
    assert_equal @enrollment, Enrollment.sole
    assert @enrollment.reload.active?
    branch(@app, @revision)
    stub_request(:get, repo_url(@app, "git/trees/#{@revision}")).with(query: { recursive: true })
      .to_return_json(body: { tree: [], truncated: false })
    DiscoveryJob.perform_now(@app)
    assert_empty @enrollment.consumers
    get enrollment_path(@enrollment)
    assert_select "a[href^='/consumers/']", count: 0
  end

  private

  def private_regression
    I18n.t("checks.private_apps", count: 1, outcome: I18n.t("coverage_states.regression"))
  end

  def request_testing
    sign_in_as @owner
    post enrollments_path, params: { repository_id: @app.id, target: @producer.full_name, lockfile: "apps/Gemfile.lock", allow_forks: "0" }
    @enrollment = Enrollment.sole
    assert_redirected_to enrollment_path(@enrollment)
  end

  def public_lookup(repo)
    repository_lookup(repo, "public")
  end

  def repository_lookup(repo, visibility)
    account = repo.github_installation.account
    stub_request(:get, repo_url(repo)).to_return_json(body: { id: repo.github_id, archived: false, visibility: visibility, name: repo.name, full_name: repo.full_name,
      owner: { id: account.github_id, login: account.login, type: account.kind.capitalize } })
  end

  def repo_url(repo, suffix = nil)
    [ "https://api.github.com/repos", repo.full_name, suffix ].compact.join("/")
  end

  def auth(repo)
    { "Authorization" => "token installation-#{repo.id}" }
  end

  def branch(repo, sha)
    stub_request(:get, repo_url(repo, "branches/main")).with(headers: auth(repo)).to_return_json(body: { commit: { sha: sha } })
  end

  def stub_lockfile
    branch(@app, @revision)
    tree = %w[Gemfile.lock apps/Gemfile.lock].map { |path| { path: path, type: "blob", mode: "100644", sha: @base } }
    stub_request(:get, repo_url(@app, "git/trees/#{@revision}")).with(query: { recursive: true })
      .to_return_json(body: { tree: tree, truncated: false })
    lock = "GEM\n  remote: https://rubygems.org/\n  specs:\n    billing (1.0)\n\nPLATFORMS\n  ruby\n\nDEPENDENCIES\n  billing\n"
    stub_request(:get, repo_url(@app, "git/blobs/#{@base}")).to_return_json(body: { content: Base64.strict_encode64(lock) })
  end

  def enabled_consumer(enrollment, app)
    create(:consumer, :enabled, library: @library, repository: app, enrollment: enrollment, lockfile: enrollment.lockfile)
  end

  def pull_request(fork:, draft: false)
    pr = { state: "open", draft: draft, mergeable: true, merge_commit_sha: @merge,
      base: { ref: "main", sha: @base, repo: { id: @producer.github_id } },
      head: { sha: @head, repo: { id: fork ? 999 : @producer.github_id } } }
    stub_request(:get, repo_url(@producer, "pulls/31")).to_return_json(body: pr)
    stub_request(:get, repo_url(@producer, "commits/#{@merge}")).to_return_json(body: { parents: [ { sha: @base }, { sha: @head } ] })
  end

  def attempt(failure = nil)
    { "artifact" => "f" * 64, "installed" => "f" * 64, "dependencies" => "d" * 64,
      "status" => failure ? "fail" : "pass", "failure" => failure }.compact
  end
end
