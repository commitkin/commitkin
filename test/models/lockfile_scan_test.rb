require "test_helper"

class LockfileScanTest < ActiveSupport::TestCase
  setup do
    @installation = github_installations(:one)
    @library = create(:library, repository: repositories(:one), name: "billing")
    @app = create(:repository, github_installation: @installation, default_branch: "main")
    stub_github_installation_token(@installation)
  end

  test "records direct and transitive consumers from every lockfile, then skips an unchanged branch" do
    stub_branch("a" * 40)
    tree = stub_tree("a" * 40, "Gemfile.lock" => "1" * 40, "engines/admin/Gemfile.lock" => "2" * 40, "README.md" => "3" * 40)
    stub_blob("1" * 40, direct: true)
    stub_blob("2" * 40, direct: false)

    @app.scan_lockfiles
    assert_equal [ [ "Gemfile.lock", true ], [ "engines/admin/Gemfile.lock", false ] ], @app.consumers.pluck(:lockfile, :direct).sort

    @app.reload.scan_lockfiles
    assert_requested tree, times: 1
  end

  test "lockfiles that no longer use the package remove their consumers" do
    stub_branch("a" * 40)
    stub_tree("a" * 40, "Gemfile.lock" => "1" * 40)
    stub_blob("1" * 40, direct: true)
    @app.scan_lockfiles

    stub_branch("b" * 40)
    stub_tree("b" * 40, {})
    @app.reload.scan_lockfiles

    assert_empty @app.consumers
  end

  test "a missing branch is resolved from current repository metadata" do
    @app.update!(default_branch: "master")
    url = "https://api.github.com/repos/#{@app.full_name}"
    stub_request(:get, "#{url}/branches/master").to_return(status: 404)
    stub_request(:get, "#{url}/branches").with(query: { per_page: "1" }).to_return_json(body: [ { name: "feature" } ])
    stub_request(:get, url).to_return_json(body: { id: @app.github_id, default_branch: "main" })
    stub_branch("a" * 40)
    stub_tree("a" * 40, {})

    @app.scan_lockfiles

    assert_equal "main", @app.reload.default_branch
    assert_equal "a" * 40, @app.lockfile_scan.revision
  end

  test "a repository without branches waits for its first push" do
    url = "https://api.github.com/repos/#{@app.full_name}/branches"
    stub_request(:get, "#{url}/main").to_return(status: 404)
    stub_request(:get, url).with(query: { per_page: "1" }).to_return_json(body: [])

    @app.scan_lockfiles

    assert_nil @app.reload.lockfile_scan
  end

  test "a repository access failure still surfaces" do
    url = "https://api.github.com/repos/#{@app.full_name}/branches"
    stub_request(:get, "#{url}/main").to_return(status: 404)
    stub_request(:get, url).with(query: { per_page: "1" }).to_return(status: 404)

    assert_raises(Octokit::NotFound) { @app.scan_lockfiles }
  end

  test "a second delivery reuses a scan completed after it loaded the repository" do
    assert_nil @app.lockfile_scan
    stub_branch("a" * 40)
    tree = stub_tree("a" * 40, {})

    Repository.find(@app.id).scan_lockfiles
    @app.scan_lockfiles

    assert_requested tree, times: 1
  end

  test "scans a nested npm app for the npm library even when a gem has the same name" do
    npm = create(:library, repository: create(:repository, github_installation: @installation), ecosystem: "npm", name: "billing", manifest_path: "package.json")
    stub_branch("a" * 40)
    stub_tree("a" * 40, "web/package-lock.json" => "1" * 40, "web/package.json" => "2" * 40, "orphan/package-lock.json" => "3" * 40)
    packages = { "" => { dependencies: { billing: "^2" } }, "node_modules/billing" => { version: "2.1.0", resolved: "https://registry.npmjs.org/billing/-/billing.tgz", integrity: "sha512-fixture" } }
    lock = { lockfileVersion: 3, packages: }.to_json
    stub_request(:get, "https://api.github.com/repos/#{@app.full_name}/git/blobs/#{"1" * 40}").to_return_json(body: { content: Base64.strict_encode64(lock) })

    @app.scan_lockfiles
    assert_equal [ [ npm.id, "web/package-lock.json", "2.1.0", true ] ], @app.consumers.pluck(:library_id, :lockfile, :locked_version, :direct)
    match = @app.consumers.sole
    match.update!(state: "enabled", configuration_key: SecureRandom.uuid, framework: "node", command: "node --test")

    stub_branch("b" * 40)
    stub_tree("b" * 40, "web/package-lock.json" => "4" * 40, "web/package.json" => "2" * 40)
    packages["node_modules/other/node_modules/billing"] = packages["node_modules/billing"]
    lock = { lockfileVersion: 3, packages: }.to_json
    stub_request(:get, "https://api.github.com/repos/#{@app.full_name}/git/blobs/#{"4" * 40}").to_return_json(body: { content: Base64.strict_encode64(lock) })
    @app.reload.scan_lockfiles
    assert_equal [ "npm_multiple_copies", "discovered", nil ], match.reload.attributes.values_at("discovery_issue", "state", "configuration_key")
    assert_raises(ActiveRecord::RecordInvalid) { match.verify!("node --test", framework: "node") }
  end

  test "an unreadable npm lockfile keeps its configured consumer" do
    npm = create(:library, repository: create(:repository, github_installation: @installation), ecosystem: "npm", name: "billing", manifest_path: "package.json")
    stub_branch("a" * 40)
    stub_tree("a" * 40, "package-lock.json" => "1" * 40, "package.json" => "2" * 40)
    packages = { "" => { dependencies: { billing: "^2" } }, "node_modules/billing" => { version: "2.1.0", resolved: "https://registry.npmjs.org/billing/-/billing.tgz", integrity: "sha512-fixture" } }
    stub_request(:get, "https://api.github.com/repos/#{@app.full_name}/git/blobs/#{"1" * 40}").to_return_json(body: { content: Base64.strict_encode64({ lockfileVersion: 3, packages: }.to_json) })
    @app.scan_lockfiles
    match = @app.consumers.find_by!(library: npm)
    match.update!(state: "enabled", configuration_key: SecureRandom.uuid, framework: "node", command: "node --test")

    stub_branch("b" * 40)
    stub_tree("b" * 40, "package-lock.json" => "3" * 40, "package.json" => "2" * 40)
    stub_request(:get, "https://api.github.com/repos/#{@app.full_name}/git/blobs/#{"3" * 40}").to_return_json(body: { content: Base64.strict_encode64("<<<<<<< HEAD\n{}") })
    assert_no_error_reported { @app.reload.scan_lockfiles }

    assert_equal "enabled", match.reload.state

    stub_branch("c" * 40)
    stub_tree("c" * 40, "package-lock.json" => "4" * 40, "package.json" => "2" * 40)
    stub_request(:get, "https://api.github.com/repos/#{@app.full_name}/git/blobs/#{"4" * 40}").to_return_json(body: { content: Base64.strict_encode64({ lockfileVersion: 3, packages: [ "billing" ] }.to_json) })
    assert_error_reported(TypeError) { @app.reload.scan_lockfiles }

    assert_equal "enabled", match.reload.state
  end

  test "a conflicted Gemfile.lock keeps its consumer without blocking other lockfiles" do
    stub_branch("a" * 40)
    stub_tree("a" * 40, "Gemfile.lock" => "1" * 40, "engines/admin/Gemfile.lock" => "2" * 40)
    stub_blob("1" * 40, direct: true)
    stub_blob("2" * 40, direct: true)
    @app.scan_lockfiles

    stub_branch("b" * 40)
    stub_tree("b" * 40, "Gemfile.lock" => "3" * 40, "engines/admin/Gemfile.lock" => "4" * 40)
    stub_request(:get, "https://api.github.com/repos/#{@app.full_name}/git/blobs/#{"3" * 40}").to_return_json(body: { content: Base64.strict_encode64("<<<<<<< HEAD\nGEM\n=======\n>>>>>>> other\n") })
    stub_blob("4" * 40, direct: false)
    @app.reload.scan_lockfiles

    assert_equal [ [ "Gemfile.lock", true ], [ "engines/admin/Gemfile.lock", false ] ], @app.consumers.pluck(:lockfile, :direct).sort
  end

  test "prefers the nested uv lock internally and honors an explicitly enrolled pip file" do
    internal = create(:library, ecosystem: "python", name: "billing", manifest_path: "pyproject.toml",
      repository: create(:repository, github_installation: @installation))
    external = create(:library, ecosystem: "python", name: "billing", manifest_path: "pyproject.toml",
      repository: create(:repository))
    enrollment = create(:enrollment, producer: external.repository, app: @app, lockfile: "web/requirements.txt")
    stub_branch("a" * 40)
    stub_tree("a" * 40, "web/uv.lock" => "1" * 40, "web/pyproject.toml" => "2" * 40, "web/requirements.txt" => "3" * 40)
    uv = <<~TOML
      version = 1
      [[package]]
      name = "app"
      source = {virtual = "."}
      dependencies = [{name = "billing"}]
      [[package]]
      name = "billing"
      version = "3.1"
      source = {registry = "https://pypi.org/simple"}
    TOML
    { "1" => uv, "2" => "# Türkçe — İstanbul\n[project]\nname = 'consumer'\n", "3" => "Billing==3.0 --hash=sha256:#{"a" * 64}" }.each do |digit, content|
      stub_request(:get, "https://api.github.com/repos/#{@app.full_name}/git/blobs/#{digit * 40}").to_return_json(body: { content: Base64.strict_encode64(content) })
    end
    @app.scan_lockfiles
    assert_equal [ [ "web/uv.lock", true ] ], @app.consumers.where(library: internal).pluck(:lockfile, :direct)
    assert_equal [ [ "web/requirements.txt", nil, enrollment.id ] ], @app.consumers.where(library: external).pluck(:lockfile, :direct, :enrollment_id)
  end

  { "at the same revision" => "a", "after an unrelated push" => "b" }.each do |scenario, head|
    test "recovers a cached Unicode discovery miss #{scenario}" do
      library = create(:library, ecosystem: "python", name: "billing", manifest_path: "pyproject.toml",
        repository: create(:repository, github_installation: @installation))
      pins_sha, manifest_sha = "1" * 40, "2" * 40
      files = { "requirements.txt" => pins_sha, "pyproject.toml" => manifest_sha }
      # The previous scanner persisted both digests even when TOML parsing failed.
      old_scope = [ [ @library.id, library.id ].sort, [] ]
      old_files = [ [ "requirements.txt", pins_sha, { "pyproject.toml" => manifest_sha } ] ]
      @app.create_lockfile_scan!(revision: "a" * 40, scope_digest: Digest::SHA256.hexdigest(old_scope.to_json),
        lockfiles_digest: Digest::SHA256.hexdigest(old_files.to_json))
      stub_branch(head * 40)
      tree = stub_tree(head * 40, files)
      { pins_sha => "billing==3.0 --hash=sha256:#{"a" * 64}", manifest_sha => "# Türkçe — İstanbul\n[project]\ndependencies = ['billing']" }.each do |sha, content|
        stub_request(:get, "https://api.github.com/repos/#{@app.full_name}/git/blobs/#{sha}").to_return_json(body: { content: Base64.strict_encode64(content) })
      end

      @app.scan_lockfiles
      assert_equal [ [ library.id, "3.0", true ] ], @app.consumers.pluck(:library_id, :locked_version, :direct)
      @app.reload.scan_lockfiles
      assert_requested tree, times: 1
    end
  end

  test "an enrolled Go module uses the consented path and rescans changes to its workspace" do
    name = "example.org/prices/v3"
    library = create(:library, ecosystem: "go", name:, manifest_path: "v3/go.mod", repository: create(:repository))
    enrollment = create(:enrollment, producer: library.repository, app: @app, lockfile: "shop/go.mod")
    files = { "shop/go.mod" => "1" * 40, "shop/go.sum" => "2" * 40, "other/go.mod" => "3" * 40, "go.work" => "4" * 40 }
    stub_branch("a" * 40)
    stub_tree("a" * 40, files)
    { "1" => "module example.org/shop\ngo 1.27\nrequire #{name} v3.1.0 // indirect",
      "4" => "go 1.27\nuse ./other", "5" => "go 1.27\nuse (\n ./shop\n)" }.each do |digit, contents|
      stub_request(:get, "https://api.github.com/repos/#{@app.full_name}/git/blobs/#{digit * 40}")
        .to_return_json(body: { content: Base64.strict_encode64(contents) })
    end
    @app.scan_lockfiles
    consumer = @app.consumers.sole
    assert_equal [ enrollment.id, "shop/go.mod", "v3.1.0", false, nil ], consumer.attributes.values_at("enrollment_id", "lockfile", "locked_version", "direct", "discovery_issue")
    consumer.update!(command: "go test ./...", state: :enabled, configuration_key: SecureRandom.uuid)

    stub_branch("b" * 40)
    stub_tree("b" * 40, files.merge("go.work" => "5" * 40))
    @app.reload.scan_lockfiles
    assert_equal [ "go_workspace", "discovered", nil ], consumer.reload.attributes.values_at("discovery_issue", "state", "configuration_key")
  end

  test "Cargo discovery respects the enrolled lockfile and changes to sibling or ancestor manifests" do
    lib = create(:library, ecosystem: "rust", name: "prices", manifest_path: "Cargo.toml", repository: create(:repository))
    enrollment = create(:enrollment, producer: lib.repository, app: @app, lockfile: "api/Cargo.lock")
    files = { "api/Cargo.lock" => "1" * 40, "api/Cargo.toml" => "2" * 40, "other/Cargo.lock" => "3" * 40, "other/Cargo.toml" => "4" * 40 }
    stub_branch("a" * 40)
    stub_tree("a" * 40, files)
    lock = "[[package]]\nname='prices'\nversion='1.2.0'\nsource='#{CargoLockfile::REGISTRY}'\nchecksum='#{"a" * 64}'"
    { "1" => lock, "2" => "[package]\nname='api'\n[dev-dependencies]\nprice = { package='prices', version='1' }",
      "5" => "[workspace]\nmembers=['api']" }.each do |digit, contents|
      stub_request(:get, "https://api.github.com/repos/#{@app.full_name}/git/blobs/#{digit * 40}")
        .to_return_json(body: { content: Base64.strict_encode64(contents) })
    end
    @app.scan_lockfiles
    consumer = @app.consumers.sole
    assert_equal [ enrollment.id, true, nil ], consumer.attributes.values_at("enrollment_id", "direct", "discovery_issue")
    consumer.update!(command: "cargo test --lib", configuration_key: SecureRandom.uuid, state: :enabled)
    stub_branch("b" * 40)
    stub_tree("b" * 40, files.merge("Cargo.toml" => "5" * 40))
    @app.reload.scan_lockfiles
    assert_equal [ "rust_workspace", "discovered" ], consumer.reload.attributes.values_at("discovery_issue", "state")
  end

  test "Composer enrollment reads only its approved app and rescans a changed sibling manifest" do
    lib = create(:library, ecosystem: "php", name: "acme/prices", manifest_path: "composer.json", repository: create(:repository))
    enrollment = create(:enrollment, producer: lib.repository, app: @app, lockfile: "shop/composer.lock")
    files = { "shop/composer.lock" => "1" * 40, "shop/composer.json" => "2" * 40, "other/composer.lock" => "3" * 40, "other/composer.json" => "4" * 40 }
    stub_branch("a" * 40)
    stub_tree("a" * 40, files)
    entry = { name: lib.name, version: "1.2.0", dist: { type: "zip", reference: "a" * 40, url: "https://example.com/prices.zip" } }
    { "1" => { packages: [ entry ] }, "2" => { "require-dev" => { lib.name => "^1" } }, "5" => { replace: { lib.name => "*" } } }.each do |digit, body|
      stub_request(:get, "https://api.github.com/repos/#{@app.full_name}/git/blobs/#{digit * 40}")
        .to_return_json(body: { content: Base64.strict_encode64(body.to_json) })
    end
    @app.scan_lockfiles
    consumer = @app.consumers.sole
    assert_equal [ enrollment.id, "shop/composer.lock", true, nil ], consumer.attributes.values_at("enrollment_id", "lockfile", "direct", "discovery_issue")
    consumer.update!(command: "vendor/bin/phpunit", configuration_key: SecureRandom.uuid, state: :enabled)
    stub_branch("b" * 40)
    stub_tree("b" * 40, files.merge("shop/composer.json" => "5" * 40))
    @app.reload.scan_lockfiles
    assert_equal [ false, "php_substitute", "discovered" ], consumer.reload.attributes.values_at("direct", "discovery_issue", "state")
  end

  private

  def stub_branch(sha)
    stub_request(:get, "https://api.github.com/repos/#{@app.full_name}/branches/main").to_return_json(body: { commit: { sha: } })
  end

  def stub_tree(sha, files)
    stub_request(:get, "https://api.github.com/repos/#{@app.full_name}/git/trees/#{sha}").with(query: { recursive: "true" })
      .to_return_json(body: { truncated: false, tree: files.map { |path, blob| { path:, sha: blob, type: "blob", mode: "100644" } } })
  end

  def stub_blob(sha, direct:)
    lock = "GEM\n  remote: https://rubygems.org/\n  specs:\n    billing (2.1)\n\nPLATFORMS\n  ruby\n\nDEPENDENCIES\n#{"  billing\n" if direct}"
    stub_request(:get, "https://api.github.com/repos/#{@app.full_name}/git/blobs/#{sha}").to_return_json(body: { content: Base64.strict_encode64(lock) })
  end
end
