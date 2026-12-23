require "test_helper"

class CLIInvestigationsTest < ActionDispatch::IntegrationTest
  setup do
    @user = users(:one)
    @producer = repositories(:one)
    @library = create(:library, repository: @producer)
    @run = create(:comparison, library: @library)
    @consumer = create(:consumer, :enabled, library: @library)
    @execution = record(@consumer)
    @token = @user.rotate_cli_token!
    stub_github_access(@user, repositories: [ @producer, @consumer.repository ])
  end

  test "run, PR and checked-out revision return the same authorized evidence" do
    record(create(:consumer, :enabled, library: @library))
    investigate
    assert_response :success
    assert_equal "no-store", response.headers["Cache-Control"]
    data = response.parsed_body
    assert_equal [ 1, @run.id, @run.base_sha, @run.head_sha, @run.merge_sha ], data.values_at("version", "run", "base", "head", "candidate")
    app = data.fetch("consumers").sole
    assert_equal [ @execution.id, @execution.consumer_sha, @consumer.command_arguments ], app.values_at("execution", "revision", "command")
    assert_equal @library.runner_package.stringify_keys, app.fetch("package_inputs")
    assert_equal "commitkin investigate --run #{@run.id} --execution #{@execution.id} --reproduce", app.fetch("reproduce")
    assert_equal [ "fail" ], app.fetch("candidate").pluck("status")
    assert_equal({ "base" => "test_timeout" }, app.fetch("retries"))
    assert_equal "rubygems-v2", app.fetch("base").sole["dependency_schema"]
    assert_equal [ "linux/amd64", "sha256:" + "a" * 64, "sha256:" + "b" * 64, "linux/arm64" ],
      app.fetch("environment").values_at("platform", "image_config", "postgres_config", "postgres_platform")
    assert_equal [ "sha256:" + "e" * 64, "sha256:" + "f" * 64, "linux/amd64" ],
      app.fetch("environment").values_at("prepared_image", "prepared_config", "prepared_platform")
    assert_equal [ "sha256:" + "1" * 64, "sha256:" + "2" * 64 ],
      app.fetch("environment").values_at("prepared_files_v1", "prepared_runtime_v1")
    assert_not_includes response.body, "ignored"
    [ { number: @run.number }, { head: @run.head_sha } ].each do |selector|
      investigate(producer: @producer.full_name, **selector)
      assert_equal data, response.parsed_body
    end

    stub_github_access(@user, repositories: [ @producer ])
    investigate
    assert_empty response.parsed_body.fetch("consumers")
    assert_not_includes response.body, "sensitive"
    stub_github_access(@user, repositories: [ @consumer.repository ])
    investigate
    assert_response :not_found
  end

  test "PR lookup only matches the requested producer inside the current access scope" do
    other = create(:comparison, number: @run.number, head_sha: @run.head_sha)
    stub_github_access(@user, repositories: [ @producer, @consumer.repository, other.repository ])
    investigate(producer: @producer.full_name.upcase, number: @run.number)
    assert_equal @run.id, response.parsed_body.fetch("run")

    stub_github_access(@user, repositories: [ @producer, @consumer.repository ])
    investigate(producer: other.repository.full_name, number: other.number)
    assert_response :not_found
    investigate(producer: @producer.full_name, number: [ @run.number ])
    assert_response :bad_request
  end

  test "a fresh investigation ignores previously cached access to an app" do
    with_memory_cache do
      @user.access.prime(installations: [ @producer.github_installation ], repositories: [ @producer, @consumer.repository ])
      stub_github_access(@user, repositories: [ @producer ])
      investigate
      assert_response :success
      assert_empty response.parsed_body.fetch("consumers")
      assert_not_includes response.body, "sensitive"
    end
  end

  test "multiple visible consumers share a single installation lookup" do
    other = create(:consumer, :enabled, library: @library)
    record(other)
    visible = Repository.where(id: [ @producer.id, @consumer.repository_id, other.repository_id ])
    investigation = Comparison::Investigation.new(@run, visible)
    assert_queries_match(/FROM "github_installations"/, count: 1) do
      assert_equal [ @consumer.repository.full_name, other.repository.full_name ].sort, investigation.document[:consumers].pluck(:repository).sort
    end
  end

  test "device logins can investigate independently of automation token rotation" do
    @token = @user.cli_sessions.issue!(device_name: "Laptop")
    @user.rotate_cli_token!
    investigate
    assert_response :success
    delete "/api/cli/session", headers: { "Authorization" => "Bearer #{@token}" }
    investigate
    assert_response :unauthorized
  end

  test "discovery and investigation use the same revocable token" do
    get "/api/cli/consumers", params: { producer: @producer.full_name }, headers: { "Authorization" => "Bearer #{@token}" }
    assert_response :success
    investigate
    assert_response :success

    replacement = @user.rotate_cli_token!
    investigate
    assert_response :unauthorized
    @token = replacement
    investigate
    assert_response :success
    sign_in_as @user
    delete cli_token_path
    investigate
    assert_response :unauthorized
  end

  test "ambiguous heads require selection and superseded runs are historical only" do
    other = create(:comparison, library: @library, head_sha: @run.head_sha)
    investigate(producer: @producer.full_name, head: @run.head_sha)
    assert_response :conflict
    @run.supersede!
    investigate
    assert_equal "superseded", response.parsed_body["status"]
    investigate(producer: @producer.full_name, head: @run.head_sha)
    assert_equal other.id, response.parsed_body["run"]
  end

  test "missing inputs leave evidence readable without substituting the current configuration" do
    @execution.update!(evidence: @execution.evidence.except("inputs"))
    investigate
    app = response.parsed_body.fetch("consumers").sole
    assert_equal [ "fail" ], app.fetch("candidate").pluck("status")
    assert_equal({ "base" => "test_timeout" }, app.fetch("retries"))
    assert_includes app.fetch("missing"), "configuration"
    assert_empty app.slice("reproduce", "package_inputs", "command", "lockfile", "framework")
  end

  test "recorded inputs survive reconfiguration and detached evidence is erased" do
    @consumer.disable!
    investigate
    assert_equal "Gemfile.lock", response.parsed_body.fetch("consumers").sole["lockfile"]
    @consumer.destroy!
    assert_empty @execution.reload.evidence
    investigate
    assert_empty response.parsed_body.fetch("consumers")
  end

  test "the check and page provide a copyable command without disclosing app details" do
    command = "commitkin investigate --run #{@run.id}"
    summary = Comparison::CheckOutput.new(@run).github_summary
    assert_includes summary, command
    assert_not_includes summary, "--json"
    assert_not_includes summary, "sensitive"
    sign_in_as @user
    get comparison_path(@run)
    assert_select "section[aria-labelledby=investigate] code", text: command, count: 1
  end

  private

  def record(consumer)
    execution = create(:execution, consumer:, comparison: @run, kind: "comparison", candidate_sha: @run.merge_sha,
      base_sha: @run.base_sha, consumer_sha: generate(:git_sha))
    pass = { "status" => "pass", "artifact" => "a" * 64, "installed" => "a" * 64, "dependencies" => "b" * 64, "dependency_schema" => "rubygems-v2" }
    failure = pass.merge("status" => "fail", "failure" => "sensitive")
    execution.report!("base" => [ pass ], "candidate" => [ failure ], "retries" => { "base" => "test_timeout" }, "environment" => {
      "platform" => "linux/amd64", "ignored" => "ignored", "image" => "sha256:" + "c" * 64, "image_config" => "sha256:" + "a" * 64,
      "prepared_image" => "sha256:" + "e" * 64, "prepared_config" => "sha256:" + "f" * 64, "prepared_platform" => "linux/amd64",
      "prepared_files_v1" => "sha256:" + "1" * 64, "prepared_runtime_v1" => "sha256:" + "2" * 64,
      "postgres" => "sha256:" + "d" * 64, "postgres_config" => "sha256:" + "b" * 64, "postgres_platform" => "linux/arm64"
    })
    execution
  end

  def investigate(**params)
    get "/api/cli/investigations", params: params.presence || { run: @run.id }, headers: { "Authorization" => "Bearer #{@token}" }
  end
end
