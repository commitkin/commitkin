FactoryBot.define do
  sequence :git_sha do
    SecureRandom.hex(20)
  end

  factory :github_account, class: "GitHubAccount" do
    sequence(:github_id) { |n| 200_000_000 + n }
    sequence(:login) { |n| "account-#{n}" }
    kind { "organization" }

    trait :user do
      kind { "user" }
    end
  end

  factory :github_installation, class: "GitHubInstallation" do
    sequence(:github_id) { |n| 1_000_000 + n }
    association :account, factory: :github_account
  end

  factory :repository do
    github_installation
    sequence(:github_id) { |n| 2_000_000 + n }
    sequence(:name) { |n| "repo-#{n}" }
    private { false }
  end

  factory :library do
    initialize_with { new(attributes) }
    repository
    sequence(:name) { |n| "library-#{n}" }
    ecosystem { "rubygems" }
    manifest_path { "#{name}.gemspec" }
  end

  factory :consumer do
    library
    repository { association(:repository, github_installation: library.repository.github_installation) }
    lockfile { "Gemfile.lock" }
    locked_version { "1.0" }
    direct { true }

    trait :enabled do
      state { "enabled" }
      configuration_key { SecureRandom.uuid }
      command { "bundle exec rspec" }
    end
  end

  factory :public_consumer_suggestion do
    association :library, ecosystem: "go", name: "example.org/prices", manifest_path: "go.mod"
    sequence(:repository_full_name) { |n| "public-org/app-#{n}" }
    canonical_module { "github.com/#{repository_full_name}" }
    module_version { "v1.2.0" }
    discovery_source { "automatic" }
    stars { 250 }
    dependents_count { 12 }
    requires_count { 18 }
    linked_tests_count { 4 }
    sequence(:admission_rank)
    diversity_score { 8.45 }
    new_symbols_count { 3 }
    symbols { [ "#{library.name}.New", "#{library.name}.Client.Do" ] }
    reasons { [ "Covers 3 new exported symbol(s) (2 total)", "250 GitHub stars" ] }
    discovered_at { Time.current }
  end

  factory :enrollment do
    association :producer, factory: :repository
    association :app, factory: :repository
    producer_account { producer.github_installation.account }
    producer_name { producer.name }
    consumer_account { app.github_installation.account }
    producer_approved_at { Time.current }
    consumer_approved_at { Time.current }
    consented_visibility { app.private? ? "private" : "public" }
    lockfile { "Gemfile.lock" }

    # A package maintainer's invitation to an owner who has not yet picked an app.
    trait :invitation do
      app { nil }
      consumer_github_id { nil }
      consumer_account { association(:github_account) }
      consumer_approved_at { nil }
      consented_visibility { nil }
      lockfile { nil }
    end
  end

  factory :comparison do
    library
    sequence(:number)
    base_sha { generate(:git_sha) }
    head_sha { generate(:git_sha) }
    merge_sha { generate(:git_sha) }
    status { "running" }
  end

  factory :execution do
    association :consumer, :enabled
    kind { "verification" }
    configuration_key { consumer.configuration_key }
    command { consumer.command }
    locked_version { consumer.locked_version }
    base_sha { generate(:git_sha) }
    candidate_sha { base_sha }
  end

  factory :erasure do
    sequence(:owner_key) { |n| Erasure.key(:owner, n) }
  end

  factory :webhook_delivery do
    delivery_id { SecureRandom.uuid }
    event { "push" }
    payload { {} }
  end

  factory :session do
    user
  end

  factory :setup_recipe do
    schema_version { SetupRecipe::SCHEMA_VERSION }
    ecosystem { "go" }
    sequence(:consumer_repo) { |n| "recipe-org/consumer-#{n}" }
    pinned_sha { generate(:git_sha) }
    base_image { "ck-setup-base-#{ecosystem}:v1" }
    apt_packages { [] }
    env { { "CI" => "true" } }
    setup_cmds { [ "go mod download" ] }
    test_cmd { "go test" }
    green_tests { [ "./pkg/core" ] }
    swap_hooks do
      strategy = {
        "npm" => "node_modules_mount",
        "python" => "pythonpath_sitecustomize",
        "go" => "gowork_replace",
        "rust" => "cargo_config_patch",
        "ruby" => "rubylib_prepend"
      }.fetch(ecosystem, "gowork_replace")
      { "strategy" => strategy, "proof_path" => "/upstream" }
    end
    immutability_sha256 { SecureRandom.hex(32) }
    admitted_via { "deterministic" }
    base_pass_count { 24 }
    median_runtime_s { 17.4 }
    verified_at { Time.current }

    transient do
      upstream_packages { [ "example.org/prices" ] }
    end

    after(:create) do |recipe, evaluator|
      Array(evaluator.upstream_packages).each do |pkg|
        recipe.dependencies.find_or_create_by!(ecosystem: recipe.ecosystem, upstream_package: pkg)
      end
    end
  end

  factory :setup_recipe_dependency do
    setup_recipe
    ecosystem { setup_recipe.ecosystem }
    sequence(:upstream_package) { |n| "example.org/pkg-#{n}" }
  end

  factory :user do
    sequence(:github_id) { |n| 3_000_000 + n }
    sequence(:login) { |n| "user-#{n}" }
    name { "Test User" }
    avatar_url { "https://avatars.githubusercontent.com/u/#{github_id}" }
    github_access_token { "gho_test_token_#{github_id}" }
  end
end
