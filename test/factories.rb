FactoryBot.define do
  sequence :git_sha do
    SecureRandom.hex(20)
  end

  factory :github_user, class: "GitHubUser" do
    sequence(:github_id) { |n| 1_000_000 + n }
    sequence(:node_id) { |n| "U_kgDO#{SecureRandom.hex(8)}#{n.to_s.rjust(4, '0')}" }
    sequence(:login) { |n| "user#{n}" }
    avatar_url { "https://avatars.githubusercontent.com/u/#{github_id}" }
    type { "User" }
  end

  factory :github_organization, class: "GitHubOrganization" do
    sequence(:github_id) { |n| 200_000_000 + n }
    sequence(:node_id) { |n| "O_kgDO#{SecureRandom.hex(8)}#{n.to_s.rjust(4, '0')}" }
    sequence(:login) { |n| "org-#{n}" }
    avatar_url { "https://avatars.githubusercontent.com/u/#{github_id}?v=4" }
  end

  factory :github_installation, class: "GitHubInstallation" do
    sequence(:github_id) { |n| 1_000_000 + n }
    association :account, factory: :github_organization
    html_url { "https://github.com/installation/#{github_id}" }
    default_access_tokens_url { "https://api.github.com/app/installations/#{github_id}/access_tokens" }
    repository_selection { "all" }
    permissions { {} }
    github_created_at { nil }
    github_updated_at { nil }
  end

  factory :repository do
    github_installation
    sequence(:github_id) { |n| 2_000_000 + n }
    sequence(:node_id) { |n| "R_kgDO#{SecureRandom.hex(8)}#{n.to_s.rjust(4, '0')}" }
    sequence(:name) { |n| "repo-#{n}" }
    private { false }
  end

  factory :library do
    repository
    sequence(:name) { |n| "library-#{n}" }
    gemspec_path { "#{name}.gemspec" }
  end

  factory :consumer do
    library
    repository { association(:repository, github_installation: library.repository.github_installation) }
    lockfile { "Gemfile.lock" }
    version { "1.0" }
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
    producer_owner_id { producer.github_installation.account.github_id }
    producer_name { producer.full_name }
    consumer_owner_id { app.github_installation.account.github_id }
    consumer_owner_login { app.owner }
    producer_approved { true }
    consented_private { app.private? }
    lockfile { "Gemfile.lock" }
  end

  factory :execution do
    association :consumer, :enabled
    configuration_key { consumer.configuration_key }
    command { consumer.command }
    base_sha { generate(:git_sha) }
    candidate_sha { generate(:git_sha) }
  end

  factory :user do
    association :github_user, factory: :github_user
    github_id { github_user.github_id }
    name { "Test User" }
    email { "#{github_user.login}@example.com" }
    avatar_url { "https://avatars.githubusercontent.com/u/#{github_user.github_id}" }
    github_access_token { "gho_test_token_#{github_user.github_id}" }
  end

  factory :user_github_installation do
    user
    github_installation
    role { "member" }
    synced_at { Time.current }
  end
end
