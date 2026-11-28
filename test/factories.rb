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
