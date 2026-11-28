require "test_helper"

class CliAccessTest < ActionDispatch::IntegrationTest
  setup do
    @user = users(:one)
    @producer = repositories(:one)
    @app = create(:repository, github_installation: @producer.github_installation, default_branch: "main")
    @hidden = create(:repository, github_installation: @producer.github_installation, default_branch: "main")
    library = @producer.libraries.create!(name: "billing", gemspec_path: "billing.gemspec")
    [ @app, @hidden ].each do |repo|
      library.consumers.create!(repository: repo, lockfile: "Gemfile.lock", direct: true, version: "1.0", state: "enabled", command: "bundle exec rspec")
    end
    library.consumers.create!(repository: @app, lockfile: "other/Gemfile.lock", direct: true, version: "1.0")
    @token = @user.rotate_cli_token!
    stub_visible_repositories(@user, repositories: [ @producer, @app ])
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
    stub_visible_repositories(@user, repositories: [ @app ])
    discover
    assert_response :not_found
  end

  test "rotation and revocation immediately invalidate prior tokens" do
    sign_in_as @user
    post cli_token_path
    assert_response :created
    assert_equal "no-store", response.headers["Cache-Control"]
    assert_select "code" do |elements|
      next_token = elements.first.text
      discover
      assert_response :unauthorized
      @token = next_token
    end
    discover
    assert_response :success
    delete cli_token_path
    assert_redirected_to installations_path
    discover
    assert_response :unauthorized
  end

  test "previously installed downloads still work with a newer manifest" do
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
    digest = "d" * 64
    RunnerRelease.stub(:digests, { "linux-amd64" => digest }) { get runner_downloads_path }
    assert_response :success
    assert_select "a[href=?]", runner_binary_path(digest: digest, platform: "linux-amd64")
  end

  private

  def discover(consumer: nil)
    get "/api/cli/consumers", params: { producer: @producer.full_name, consumer: consumer }.compact,
      headers: { "Authorization" => "Bearer #{@token}" }
  end
end
