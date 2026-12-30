require "test_helper"

class LibraryTest < ActiveSupport::TestCase
  setup { @library = create(:library, repository: repositories(:one)) }

  test "a fork pull request runs only on enrolled apps that allow forks" do
    internal = create(:consumer, :enabled, library: @library)
    create(:consumer, library: @library)
    enrollment = create(:enrollment, producer: @library.repository, allow_forks: true)
    enrolled = create(:consumer, :enabled, library: @library, repository: enrollment.app, enrollment:)

    assert_equal [ internal, enrolled ].sort_by(&:id), @library.eligible_consumers(fork: false).sort_by(&:id)
    assert_equal [ enrolled ], @library.eligible_consumers(fork: true)
  end

  test "coverage counts verified and discovered consumers per package" do
    create(:consumer, :enabled, library: @library)
    create(:consumer, library: @library)
    uncovered = create(:library)

    assert_equal({ @library.id => { verified: 1, found: 2 } }, Library.coverage([ @library, uncovered ]))
  end

  test "the setup checklist follows installation, discovery and verification" do
    assert_equal({ install: false, discover: false, verify: false }, @library.setup_checklist)

    app = create(:repository, github_installation: @library.repository.github_installation)
    assert_equal({ install: true, discover: false, verify: false }, @library.setup_checklist)

    consumer = create(:consumer, library: @library, repository: app)
    assert_equal({ install: true, discover: true, verify: false }, @library.setup_checklist)

    consumer.update!(state: "enabled", configuration_key: SecureRandom.uuid, command: "bin/rails test")
    assert_equal({ install: true, discover: true, verify: true }, @library.setup_checklist)
  end

  test "registering an npm package reads its name from the manifest" do
    stub_manifest("package.json", { name: "@acme/prices" }.to_json)
    @library = registration("npm", "package.json")

    assert @library.register
    assert_equal "@acme/prices", @library.reload.name
  end

  test "an npm workspace root cannot be registered" do
    stub_manifest("package.json", { name: "acme", workspaces: [ "packages/*" ] }.to_json)
    @library = registration("npm", "package.json")

    assert_not @library.register
    assert @library.errors.added?(:manifest_path, :invalid_npm_manifest)
  end

  test "an npm workspace member is recognized when its glob starts with ./" do
    stub_manifest("packages/prices/package.json", { name: "@acme/prices" }.to_json)
    stub_manifest("packages/package.json", nil)
    stub_manifest("package.json", { name: "acme", workspaces: [ "./packages/*" ] }.to_json)
    @library = registration("npm", "packages/prices/package.json")

    assert_not @library.register
    assert @library.errors.added?(:manifest_path, :invalid_npm_manifest)
  end

  test "a uv workspace member is recognized when its glob starts with ./" do
    stub_manifest("packages/prices/pyproject.toml", %([project]\nname = "prices"\n))
    stub_manifest("packages/pyproject.toml", nil)
    stub_manifest("pyproject.toml", %([project]\nname = "shop"\n[tool.uv.workspace]\nmembers = ["./packages/*"]\nexclude = ["./packages/legacy"]\n))
    @library = registration("python", "packages/prices/pyproject.toml")

    assert_not @library.register
    assert @library.errors.added?(:manifest_path, :invalid_python_manifest)
  end

  test "a uv workspace exclude starting with ./ keeps the project standalone" do
    stub_manifest("packages/legacy/pyproject.toml", %([project]\nname = "legacy"\n))
    stub_manifest("packages/pyproject.toml", nil)
    stub_manifest("pyproject.toml", %([project]\nname = "shop"\n[tool.uv.workspace]\nmembers = ["packages/*"]\nexclude = ["./packages/legacy"]\n))
    @library = registration("python", "packages/legacy/pyproject.toml")

    assert @library.register
  end

  test "registering a Python distribution normalizes its project name" do
    stub_manifest("pyproject.toml", %(# Türkçe — İstanbul\n[project]\nname = "Checkout_Prices"\n))
    @library = registration("python", "pyproject.toml")

    assert @library.register
    assert_equal "checkout-prices", @library.reload.name
  end

  test "a uv workspace root cannot be registered" do
    stub_manifest("pyproject.toml", %([project]\nname = "shop"\n[tool.uv.workspace]\nmembers = ["packages/*"]\n))
    @library = registration("python", "pyproject.toml")

    assert_not @library.register
    assert @library.errors.added?(:manifest_path, :invalid_python_manifest)
  end

  test "a manifest path outside the ecosystem's pattern is rejected before reading GitHub" do
    { "npm" => "../package.json", "python" => "setup.py" }.each do |ecosystem, path|
      @library = registration(ecosystem, path)

      assert_not @library.register
      assert @library.errors.added?(:manifest_path, :invalid), path
    end
  end

  test "an unparseable manifest is rejected" do
    stub_manifest("package.json", "{")
    @library = registration("npm", "package.json")

    assert_no_error_reported { assert_not @library.register }
    assert @library.errors.added?(:manifest_path, :invalid_npm_manifest)
  end

  test "a manifest without its tool's shape is rejected" do
    stub_manifest("package.json", { name: 42 }.to_json)
    @library = registration("npm", "package.json")

    assert_error_reported(TypeError) { assert_not @library.register }
    assert @library.errors.added?(:manifest_path, :invalid_npm_manifest)
  end

  test "a Go module used by a go.work workspace cannot be registered" do
    stub_manifest("prices/go.mod", "module example.org/prices\ngo 1.27\n")
    stub_manifest("prices/go.work", nil)
    stub_manifest("go.work", "go 1.27\nuse ./prices\n")
    @library = registration("go", "prices/go.mod")

    assert_not @library.register
    assert @library.errors.added?(:manifest_path, :invalid_go_manifest)
  end

  test "a malformed go.mod is rejected" do
    stub_manifest("go.mod", "module example.org/prices\nrequire (\n")
    stub_manifest("go.work", nil)
    @library = registration("go", "go.mod")

    assert_not @library.register
    assert @library.errors.added?(:manifest_path, :invalid_go_manifest)
  end

  test "the runner package names the ecosystem, package and manifest" do
    library = build(:library, ecosystem: "npm")

    assert_equal({ ecosystem: "npm", package: library.name, manifest: library.manifest_path }, library.runner_package)
  end

  test "workflow variables are prefixed with the ecosystem" do
    assert_equal "COMMITKIN_RUBYGEMS_IMAGE", build(:library).workflow_variable("COMMITKIN_IMAGE")
    assert_equal "COMMITKIN_PYTHON_IMAGE", build(:library, ecosystem: "python").workflow_variable("COMMITKIN_IMAGE")
  end

  test "discovering a public Go library enqueues automatic public Go consumer discovery" do
    @library.destroy!
    go_library = create(:library, repository: repositories(:one), ecosystem: "go", name: "example.org/prices", manifest_path: "go.mod")

    assert_enqueued_with(job: PublicGoDiscoveryJob, args: [ go_library ]) do
      go_library.discover
    end
  end

  test "discovering a private Go library does not enqueue public Go consumer discovery" do
    @library.destroy!
    repositories(:one).update!(private: true)
    go_library = create(:library, repository: repositories(:one), ecosystem: "go", name: "example.org/prices", manifest_path: "go.mod")

    assert_no_enqueued_jobs(only: PublicGoDiscoveryJob) do
      go_library.discover
    end
  end

  test "native CI action snippets and shadow-workflow commands render valid YAML for every supported ecosystem" do
    cases = [
      { ecosystem: "npm", name: "@acme/tool", manifest_path: "package.json", expected_eco: "npm" },
      { ecosystem: "python", name: "checkout-prices", manifest_path: "pyproject.toml", expected_eco: "python" },
      { ecosystem: "go", name: "example.org/prices", manifest_path: "go.mod", expected_eco: "go" },
      { ecosystem: "rust", name: "chrono", manifest_path: "Cargo.toml", expected_eco: "rust" },
      { ecosystem: "rubygems", name: "pricing", manifest_path: "pricing.gemspec", expected_eco: "ruby" }
    ]

    cases.each do |entry|
      library = build(:library, repository: repositories(:one), ecosystem: entry[:ecosystem], name: entry[:name], manifest_path: entry[:manifest_path])
      assert library.native_ci_supported?, entry[:ecosystem]

      snippet = library.native_ci_override_snippet
      parsed = YAML.safe_load(snippet)
      assert_equal 1, parsed.size
      step = parsed.first
      assert_equal "commitkin/commitkin/actions/override@master", step["uses"]
      assert_equal entry[:expected_eco], step.dig("with", "ecosystem")
      assert_equal entry[:name], step.dig("with", "package")
      assert_equal repositories(:one).full_name, step.dig("with", "repo")
      assert_equal "${{ inputs.commitkin_ref }}", step.dig("with", "ref")
      assert_nil step.dig("with", "workdir")

      shadow_cmd = library.native_ci_shadow_workflow_command
      assert_includes shadow_cmd, "commitkin shadow-workflow"
      assert_includes shadow_cmd, "--ecosystem #{entry[:expected_eco]}"
      assert_includes shadow_cmd, "--package #{Shellwords.escape(entry[:name])}"
      assert_includes shadow_cmd, "--output .github/workflows/commitkin-shadow.yml"
    end

    nested = build(:library, repository: repositories(:one), ecosystem: "go", name: "example.org/prices", manifest_path: "go.mod")
    nested_step = YAML.safe_load(nested.native_ci_override_snippet(workdir: "services/api")).first
    assert_equal "services/api", nested_step.dig("with", "workdir")
    assert_includes nested.native_ci_shadow_workflow_command(workdir: "services/api"), "--workdir services/api"

    php_library = build(:library, repository: repositories(:one), ecosystem: "php", name: "acme/prices", manifest_path: "composer.json")
    assert_not php_library.native_ci_supported?
    assert_nil php_library.native_ci_override_snippet
    assert_nil php_library.native_ci_shadow_workflow_command
  end

  private

  # A nil body stubs a file that does not exist.
  # A library's ecosystem is fixed when it's registered, so each case registers a new one.
  def registration(ecosystem, manifest_path)
    @library.destroy!
    build(:library, repository: repositories(:one), ecosystem:, manifest_path:)
  end

  def stub_manifest(path, body)
    repo = @library.repository
    stub_github_installation_token(repo.github_installation)
    request = stub_request(:get, "https://api.github.com/repos/#{repo.full_name}/contents/#{path}").with(query: { ref: repo.default_branch })
    body ? request.to_return_json(body: { type: "file", content: Base64.strict_encode64(body) }) : request.to_return(status: 404)
  end
end
