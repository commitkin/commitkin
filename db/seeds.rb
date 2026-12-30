# Synthetic demo data for local development and PR screenshots. Every name here is fictional.
return unless Rails.env.development?

User.find_or_create_by!(github_id: User::DEMO_GITHUB_ID) do |user|
  user.login = "demo"
  user.name = "Demo maintainer"
end

def installation_for(github_id:, login:, kind:, installation_id:)
  account = GitHubAccount.find_or_create_by!(github_id:) { it.assign_attributes(login:, kind:) }
  GitHubInstallation.find_or_create_by!(github_id: installation_id) { it.account = account }
end

def repository_in(installation, github_id:, name:, private: false)
  installation.repositories.find_or_create_by!(github_id:) do |repository|
    repository.assign_attributes(name:, private:, default_branch: "main")
  end
end

def verification(consumer, status:, reason: nil, detail: nil)
  return if consumer.executions.exists?

  sha = "a" * 40
  consumer.executions.create!(kind: "verification", configuration_key: consumer.configuration_key, command: consumer.command,
    locked_version: consumer.locked_version, base_sha: sha, candidate_sha: sha, status:, reason:, workflow_run_id: rand(10**9),
    evidence: detail ? { "detail" => detail } : {}, finished_at: Time.current, created_at: 2.hours.ago)
end

acme = installation_for(github_id: 9_100_001, login: "acme", kind: "organization", installation_id: 9_200_001)
pricing = repository_in(acme, github_id: 9_300_001, name: "pricing")
storefront = repository_in(acme, github_id: 9_300_002, name: "storefront")
ledger = repository_in(acme, github_id: 9_300_003, name: "ledger", private: true)
admin_panel = repository_in(acme, github_id: 9_300_004, name: "admin-panel")

library = pricing.library || pricing.create_library!(ecosystem: "rubygems", name: "pricing", manifest_path: "pricing.gemspec")

enabled = library.consumers.find_or_create_by!(repository: storefront, lockfile: "Gemfile.lock") do |consumer|
  consumer.assign_attributes(locked_version: "3.4.1", direct: true, state: "enabled", configuration_key: SecureRandom.uuid,
    command: "bundle exec rspec spec/checkout", verified_at: 2.hours.ago)
end
verification(enabled, status: "pass")

failing = library.consumers.find_or_create_by!(repository: ledger, lockfile: "Gemfile.lock") do |consumer|
  consumer.assign_attributes(locked_version: "3.2.0", direct: true, state: "setup_failed", configuration_key: SecureRandom.uuid,
    command: "bin/rails test test/models")
end
verification(failing, status: "incomplete", reason: "setup_failed", detail: "Bundler::GemNotFound: Could not find gem 'ledger-core' in locally installed gems")

library.consumers.find_or_create_by!(repository: admin_panel, lockfile: "engines/admin/Gemfile.lock") do |consumer|
  consumer.assign_attributes(locked_version: "3.4.1", direct: false)
end

northwind = installation_for(github_id: 9_100_002, login: "northwind", kind: "user", installation_id: 9_200_002)
shop = repository_in(northwind, github_id: 9_300_010, name: "shop", private: true)
enrollment = pricing.producer_enrollments.find_or_create_by!(consumer_github_id: shop.github_id) do |record|
  record.assign_attributes(producer_account: acme.account, producer_name: "pricing", consumer_account: northwind.account,
    lockfile: "Gemfile.lock", producer_approved_at: 1.day.ago, consumer_approved_at: 1.day.ago, consented_visibility: "private")
end
external = library.consumers.find_or_create_by!(repository: shop, lockfile: "Gemfile.lock") do |consumer|
  consumer.assign_attributes(enrollment:, locked_version: "3.4.0", direct: true, state: "enabled", configuration_key: SecureRandom.uuid,
    command: "bundle exec rspec")
end

contoso = GitHubAccount.find_or_create_by!(github_id: 9_100_003) { it.assign_attributes(login: "contoso", kind: "organization") }
pricing.producer_enrollments.find_or_create_by!(consumer_account: contoso, consumer_github_id: nil) do |record|
  record.assign_attributes(producer_account: acme.account, producer_name: "pricing", producer_approved_at: 3.hours.ago)
end

{ 30 => "success", 31 => "failure", 32 => nil }.each do |number, conclusion|
  next if library.comparisons.exists?(number:)

  comparison = library.comparisons.create!(number:, base_sha: SecureRandom.hex(20), head_sha: SecureRandom.hex(20), merge_sha: SecureRandom.hex(20),
    status: conclusion ? "completed" : "running", conclusion:, completed_at: (Time.current if conclusion), created_at: (33 - number).hours.ago)
  [ [ enabled, false ], [ external, true ] ].each do |consumer, advisory|
    status = conclusion.nil? ? "pending" : (conclusion == "failure" && !advisory ? "regression" : "pass")
    attempt = { "artifact" => "f" * 64, "installed" => "f" * 64, "dependencies" => "d" * 64, "status" => "pass" }
    failed = attempt.merge("status" => "fail", "failure" => "Checkout applies the discount once expected 18.00 got 17.99")
    evidence = status == "pending" ? {} : { "base" => [ attempt ], "candidate" => status == "regression" ? [ failed, failed ] : [ attempt ] }
    comparison.executions.create!(kind: "comparison", consumer:, advisory:, configuration_key: consumer.configuration_key, command: consumer.command,
      locked_version: consumer.locked_version, base_sha: comparison.base_sha, candidate_sha: comparison.merge_sha, consumer_sha: SecureRandom.hex(20),
      workflow_run_id: rand(10**9), status:, evidence:, finished_at: (Time.current unless status == "pending"))
  end
end

# Synthetic shared setup registry entries for local preview and PR media.
demo_recipes = [
  {
    "schema_version" => SetupRecipe::SCHEMA_VERSION,
    "ecosystem" => "ruby",
    "consumer_repo" => "acme/storefront",
    "pinned_sha" => "1a2b3c4d5e6f708192a3b4c5d6e7f8091a2b3c4d",
    "upstream_packages" => [ "pricing", "currency-rules" ],
    "base_image" => "ck-setup-base-ruby:v1",
    "apt_packages" => [ "libyaml-dev" ],
    "env" => { "RAILS_ENV" => "test" },
    "setup_cmds" => [ "bundle check || bundle install --local" ],
    "test_cmd" => "bundle exec rspec",
    "green_tests" => [ "spec/checkout_spec.rb", "spec/pricing_spec.rb" ],
    "swap_hooks" => { "strategy" => "rubylib_prepend", "proof_path" => "/upstream/lib/pricing.rb" },
    "immutability_sha256" => "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855",
    "admitted_via" => "deterministic",
    "base_pass_count" => 48,
    "median_runtime_s" => 15.2,
    "verified_at" => 2.hours.ago.utc.iso8601
  },
  {
    "schema_version" => SetupRecipe::SCHEMA_VERSION,
    "ecosystem" => "go",
    "consumer_repo" => "northwind/cli-runner",
    "pinned_sha" => "2b3c4d5e6f708192a3b4c5d6e7f8091a2b3c4d5e",
    "upstream_packages" => [ "example.org/flags", "example.org/output" ],
    "base_image" => "ck-setup-base-go:v1",
    "apt_packages" => [ "tzdata", "ca-certificates" ],
    "env" => { "GOTOOLCHAIN" => "local" },
    "setup_cmds" => [ "go mod download" ],
    "test_cmd" => "go test",
    "green_tests" => [ "./cmd/runner", "./pkg/format" ],
    "swap_hooks" => { "strategy" => "gowork_replace", "proof_path" => "/upstream" },
    "immutability_sha256" => "f5ca38f748a1d6eaf726b8a42fb575c3c71f1864a8143301782de13da2d9202b",
    "admitted_via" => "quarantine",
    "base_pass_count" => 84,
    "median_runtime_s" => 17.4,
    "verified_at" => 6.hours.ago.utc.iso8601
  },
  {
    "schema_version" => SetupRecipe::SCHEMA_VERSION,
    "ecosystem" => "npm",
    "consumer_repo" => "contoso/style-pipeline",
    "pinned_sha" => "3c4d5e6f708192a3b4c5d6e7f8091a2b3c4d5e6f",
    "upstream_packages" => [ "css-tokens", "asset-graph" ],
    "base_image" => "ck-setup-base-npm:v1",
    "apt_packages" => [],
    "env" => { "CI" => "true" },
    "setup_cmds" => [ "npm ci --offline" ],
    "test_cmd" => "npm test",
    "green_tests" => [ "test/pipeline.test.js", "test/tokens.test.js" ],
    "swap_hooks" => { "strategy" => "node_modules_mount", "proof_path" => "/upstream/lib/index.js" },
    "immutability_sha256" => "a665a45920422f9d417e4867efdc4fb8a04a1f3fff1fa07e998e86f7f7a27ae3",
    "admitted_via" => "ai_turn_1",
    "base_pass_count" => 16,
    "median_runtime_s" => 16.9,
    "verified_at" => 1.day.ago.utc.iso8601
  },
  {
    "schema_version" => SetupRecipe::SCHEMA_VERSION,
    "ecosystem" => "python",
    "consumer_repo" => "fabrikam/table-export",
    "pinned_sha" => "4d5e6f708192a3b4c5d6e7f8091a2b3c4d5e6f70",
    "upstream_packages" => [ "gridformat", "schemaparse" ],
    "base_image" => "ck-setup-base-python:v1",
    "apt_packages" => [ "libyaml-dev" ],
    "env" => { "PYTHONDONTWRITEBYTECODE" => "1" },
    "setup_cmds" => [ "uv pip install --system pytest" ],
    "test_cmd" => "pytest -q",
    "green_tests" => [ "tests/test_csv.py", "tests/test_json.py" ],
    "swap_hooks" => { "strategy" => "pythonpath_sitecustomize", "proof_path" => "/upstream/gridformat/__init__.py" },
    "immutability_sha256" => "2c26b46b68ffc68ff99b453c1d30413413422d706483bfa0f98a5e886266e7ae",
    "admitted_via" => "ai_turn_2",
    "base_pass_count" => 44,
    "median_runtime_s" => 18.1,
    "verified_at" => 2.days.ago.utc.iso8601
  },
  {
    "schema_version" => SetupRecipe::SCHEMA_VERSION,
    "ecosystem" => "rust",
    "consumer_repo" => "tailspin/schema-gen",
    "pinned_sha" => "5e6f708192a3b4c5d6e7f8091a2b3c4d5e6f7081",
    "upstream_packages" => [ "timekit", "wirecodec" ],
    "base_image" => "ck-setup-base-rust:v1",
    "apt_packages" => [],
    "env" => { "CARGO_INCREMENTAL" => "0" },
    "setup_cmds" => [ "cargo fetch" ],
    "test_cmd" => "cargo test --offline",
    "green_tests" => [ "--lib", "--test integration" ],
    "swap_hooks" => { "strategy" => "cargo_config_patch", "proof_path" => "/upstream/Cargo.toml" },
    "immutability_sha256" => "4e07408562bedb8b60ce05c1decfe3ad16b72230967de01f640b7e4729b49fce",
    "admitted_via" => "micro_slice",
    "base_pass_count" => 195,
    "median_runtime_s" => 23.4,
    "verified_at" => 3.days.ago.utc.iso8601
  }
]
SetupRecipe.import_bundle!({ "schema_version" => SetupRecipe::SCHEMA_VERSION, "recipes" => demo_recipes })

puts "Seeded demo data. Open /session/new, choose Sign in as demo, then select Sign In."
