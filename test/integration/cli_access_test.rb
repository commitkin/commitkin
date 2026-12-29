require "test_helper"

class CLIAccessTest < ActionDispatch::IntegrationTest
  setup do
    @user = users(:one)
    @producer = repositories(:one)
    @app = create(:repository, github_installation: @producer.github_installation, default_branch: "main")
    @hidden = create(:repository, github_installation: @producer.github_installation, default_branch: "main")
    library = create(:library, repository: @producer)
    [ @app, @hidden ].each do |repo|
      create(:consumer, :enabled, library:, repository: repo)
    end
    create(:consumer, library:, repository: @app, lockfile: "other/Gemfile.lock")
    @token = @user.cli_sessions.issue!(device_name: "Laptop")
    stub_github_access(@user, repositories: [ @producer, @app ])
  end

  test "discovery exposes verified commands only inside the caller's current repository scope" do
    discover
    assert_response :success
    assert_equal "no-store", response.headers["Cache-Control"]
    assert_equal @producer.default_branch, response.parsed_body.fetch("default_branch")
    assert_equal [ { "repository" => @app.full_name, "default_branch" => "main", "lockfile" => "Gemfile.lock",
      "command" => %w[bundle exec rspec] } ], response.parsed_body.fetch("consumers")
    discover(consumer: @hidden.full_name)
    assert_empty response.parsed_body.fetch("consumers")
    assert_not_includes response.body, @hidden.name
    stub_github_access(@user, repositories: [ @app ])
    discover
    assert_response :not_found
  end

  test "discovery drops a private app as soon as cached repository access expires" do
    @app.update!(private: true)
    with_memory_cache do
      discover
      assert_equal @app.full_name, response.parsed_body.fetch("consumers").sole.fetch("repository")

      stub_github_access(@user, repositories: [ @producer ])
      travel User::Access::TTL + 1.second do
        discover
        assert_response :success
        assert_empty response.parsed_body.fetch("consumers")
      end
    end
  end

  test "npm discovery returns the package identity and the visible verified test framework" do
    library = @producer.library.becomes!(Library::Npm)
    library.update!(name: "@acme/tool", manifest_path: "package.json")
    library.consumers.enabled.find_by!(repository: @app).update!(framework: "jest", command: "npm test", lockfile: "web/package-lock.json")

    discover
    assert_response :success
    assert_equal [ "npm", "@acme/tool", "package.json" ], response.parsed_body.values_at("ecosystem", "package", "manifest")
    assert_equal [ { "repository" => @app.full_name, "default_branch" => "main", "lockfile" => "web/package-lock.json",
      "framework" => "jest", "command" => %w[npm test] } ], response.parsed_body.fetch("consumers")
  end

  test "discovery rejects structured app filters and gap flags" do
    discover(consumer: [ @app.full_name ])
    assert_response :bad_request

    discover(include_gaps: { enabled: "true" })
    assert_response :bad_request
  end

  test "consumer discovery keeps check targets and shows only selected visible setup gaps without unverified commands" do
    library = @producer.library
    create(:consumer, library:, repository: @hidden, lockfile: "hidden/Gemfile.lock")
    create(:consumer, :enabled, library:, repository: @app, lockfile: "failed/Gemfile.lock", state: :setup_failed, command: "bundle exec rspec secret")
    create(:consumer, :enabled, library:, repository: @app, lockfile: "pending/Gemfile.lock", state: :verifying)
    create(:consumer, library:, repository: @app, lockfile: "blocked/Gemfile.lock", discovery_issue: "internal_detail")

    discover
    check = response.parsed_body
    assert_not check.key?("gaps")
    discover(include_gaps: true)
    assert_response :success
    assert_equal check, response.parsed_body.except("gaps")
    reasons = { "blocked" => "unsupported_dependency", "failed" => "setup_failed", "other" => "discovered", "pending" => "verifying" }
    expected = reasons.map do |dir, reason|
      { "repository" => @app.full_name, "lockfile" => "#{dir}/Gemfile.lock", "reason" => reason }
    end
    assert_equal expected, response.parsed_body.fetch("gaps")

    discover(consumer: @hidden.full_name, include_gaps: true)
    assert_equal check.merge("consumers" => [], "gaps" => []), response.parsed_body
    discover(consumer: "unknown/repo", include_gaps: true)
    assert_equal check.merge("consumers" => [], "gaps" => []), response.parsed_body

    stub_github_access(@user, repositories: [ @producer, @app, @hidden ])
    discover(consumer: @app.full_name.upcase, include_gaps: true)
    assert_equal check.merge("gaps" => expected), response.parsed_body
  end

  test "logging out blocks discovery for this device" do
    delete "/api/cli/session", headers: { "Authorization" => "Bearer #{@token}" }
    assert_response :no_content
    discover
    assert_response :unauthorized
  end

  test "previously installed downloads still work with a newer manifest" do
    current = "d" * 64
    RunnerRelease.stub(:digests, { "linux-amd64" => current }) do
      Dir.mktmpdir do |root|
        old_binary = Pathname.new(root).join("storage/runner-releases")
        digest = Digest::SHA256.hexdigest("previous executable")
        path = old_binary.join(digest, "commitkin-linux-amd64")
        path.dirname.mkpath
        path.write("previous executable")
        Rails.stub(:root, Pathname.new(root)) do
          get runner_binary_path(digest: digest, platform: "linux-amd64")
          assert_response :success
          assert_equal "previous executable", response.body
          get runner_binary_path(digest: "c" * 64, platform: "linux-amd64")
          assert_response :not_found
        end
      end
      get cli_path
    end
    assert_response :success
    assert_select "a[href=?]", runner_binary_path(digest: current, platform: "linux-amd64")
  end

  private

  def discover(**options)
    get "/api/cli/consumers", params: { producer: @producer.full_name, **options },
      headers: { "Authorization" => "Bearer #{@token}" }
  end
end
