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
    @token = @user.rotate_cli_token!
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

  test "rotation and revocation immediately invalidate prior tokens" do
    sign_in_as @user
    post cli_token_path
    assert_response :created
    assert_equal "no-store", response.headers["Cache-Control"]
    next_token = css_select("input#cli-token-value").first["value"]
    assert_match(/\Acommitkin_v2_[0-9a-f]{64}\z/, next_token)
    discover
    assert_response :unauthorized
    @token = next_token
    discover
    assert_response :success
    delete cli_token_path
    assert_redirected_to cli_path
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

  def discover(consumer: nil)
    get "/api/cli/consumers", params: { producer: @producer.full_name, consumer: consumer }.compact,
      headers: { "Authorization" => "Bearer #{@token}" }
  end
end
