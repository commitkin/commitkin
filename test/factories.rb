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

  factory :user do
    sequence(:github_id) { |n| 3_000_000 + n }
    sequence(:login) { |n| "user-#{n}" }
    name { "Test User" }
    avatar_url { "https://avatars.githubusercontent.com/u/#{github_id}" }
    github_access_token { "gho_test_token_#{github_id}" }
  end
end
