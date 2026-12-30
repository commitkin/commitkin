require "test_helper"

class CLISetupRecipesTest < ActionDispatch::IntegrationTest
  setup do
    @user = users(:one)
    @token = @user.cli_sessions.issue!(device_name: "Builder")
    @previous_publisher_ids = Rails.configuration.x.setup_recipe_publisher_github_ids
    Rails.configuration.x.setup_recipe_publisher_github_ids = [ @user.github_id.to_s ]
  end

  teardown do
    Rails.configuration.x.setup_recipe_publisher_github_ids = @previous_publisher_ids
  end

  test "import requires CLI bearer authentication" do
    post "/api/cli/setup_recipes/import", params: "{}", headers: { "CONTENT_TYPE" => "application/json" }
    assert_response :unauthorized
  end

  test "recipe publishing requires an approved publisher" do
    reader_token = users(:two).cli_sessions.issue!(device_name: "Reader")

    assert_no_difference [ "SetupRecipe.count", "SetupRecipeDependency.count" ] do
      post "/api/cli/setup_recipes/import", params: "{}", headers: auth_headers(reader_token)
      assert_response :forbidden
    end

    get "/api/cli/setup_recipes", headers: auth_headers(reader_token)
    assert_response :success
  end

  test "recipe publishing is disabled without approved publishers" do
    Rails.configuration.x.setup_recipe_publisher_github_ids = []

    assert_no_difference [ "SetupRecipe.count", "SetupRecipeDependency.count" ] do
      post "/api/cli/setup_recipes/import", params: "{}", headers: auth_headers
      assert_response :forbidden
    end
  end

  test "approved CLI publisher can import a bundle, merge multi-upstream dependencies, and query it back" do
    sha = "c" * 40
    digest = "d" * 64
    payload = {
      schema_version: SetupRecipe::SCHEMA_VERSION,
      recipes: [
        {
          schema_version: SetupRecipe::SCHEMA_VERSION,
          ecosystem: "python",
          consumer_repo: "jazzband/tablib",
          pinned_sha: sha,
          upstream_packages: [ "tabulate" ],
          base_image: "ck-setup-base-python:v1",
          apt_packages: [ "libyaml-dev" ],
          env: { "PYTHONDONTWRITEBYTECODE" => "1" },
          setup_cmds: [ "uv pip install --system pytest" ],
          test_cmd: "pytest -q",
          green_tests: [ "tests/test_tablib.py" ],
          swap_hooks: { strategy: "pythonpath_sitecustomize", proof_path: "/upstream/tabulate/__init__.py" },
          immutability_sha256: digest,
          admitted_via: "ai_turn_2",
          base_pass_count: 23,
          median_runtime_s: 18.48,
          verified_at: "2026-12-30T01:36:31Z"
        }
      ]
    }

    post "/api/cli/setup_recipes/import", params: payload.to_json, headers: auth_headers
    assert_response :created
    assert_equal 1, response.parsed_body["created_count"]
    assert_equal 0, response.parsed_body["updated_count"]

    # Second import for the same consumer+sha adds another upstream package.
    payload[:recipes][0][:upstream_packages] = [ "odfpy" ]
    post "/api/cli/setup_recipes/import", params: payload.to_json, headers: auth_headers
    assert_response :ok
    assert_equal 0, response.parsed_body["created_count"]
    assert_equal 1, response.parsed_body["updated_count"]
    assert_equal [ "odfpy", "tabulate" ], response.parsed_body["recipes"].sole["upstream_packages"]

    get "/api/cli/setup_recipes", params: { ecosystem: "python", package: "odfpy" }, headers: auth_headers
    assert_response :success
    assert_equal "no-store", response.headers["Cache-Control"]
    assert_equal "jazzband/tablib", response.parsed_body["recipes"].sole["consumer_repo"]
  end

  test "import rejects invalid schema bundles cleanly with 422" do
    post "/api/cli/setup_recipes/import",
      params: { schema_version: "bad.v0", recipes: [] }.to_json,
      headers: auth_headers

    assert_response :unprocessable_content
    assert_includes response.parsed_body["error"], SetupRecipe::SCHEMA_VERSION
  end

  test "index rejects unsupported ecosystem and malformed query params" do
    get "/api/cli/setup_recipes", params: { ecosystem: "cobol" }, headers: auth_headers
    assert_response :unprocessable_content

    get "/api/cli/setup_recipes", params: { ecosystem: [ "python" ] }, headers: auth_headers
    assert_response :bad_request
  end

  test "authenticated CLI can import and query micro_slice recipes" do
    payload = {
      schema_version: SetupRecipe::SCHEMA_VERSION,
      recipes: [
        {
          schema_version: SetupRecipe::SCHEMA_VERSION,
          ecosystem: "rust",
          consumer_repo: "getsentry/sentry-rust",
          pinned_sha: "e" * 40,
          upstream_packages: [ "axum" ],
          base_image: "commitkin-setup-base-rust:v1",
          apt_packages: [],
          env: { "CARGO_INCREMENTAL" => "0" },
          setup_cmds: [ "cargo fetch" ],
          test_cmd: "cargo test --offline -p sentry-tower --lib --tests",
          green_tests: [ "sentry-actix/src/lib.rs" ],
          swap_hooks: { strategy: "cargo_config_patch", proof_path: "/upstream/Cargo.toml" },
          immutability_sha256: "f" * 64,
          admitted_via: "micro_slice",
          base_pass_count: 2,
          median_runtime_s: 20.13,
          verified_at: "2026-12-30T13:20:27Z"
        }
      ]
    }

    post "/api/cli/setup_recipes/import", params: payload.to_json, headers: auth_headers
    assert_response :created
    assert_equal "micro_slice", response.parsed_body["recipes"].sole["admitted_via"]

    get "/api/cli/setup_recipes", params: { ecosystem: "rust", package: "axum" }, headers: auth_headers
    assert_response :success
    assert_equal "micro_slice", response.parsed_body["recipes"].sole["admitted_via"]
  end

  private

  def auth_headers(token = @token)
    {
      "Authorization" => "Bearer #{token}",
      "CONTENT_TYPE" => "application/json"
    }
  end
end
