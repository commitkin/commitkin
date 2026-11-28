return unless Rails.env.development?

github_user = GitHubUser.find_or_create_by!(github_id: 14_007) do |user|
  user.login = "demo"
  user.node_id = "demo-user"
end
User.find_or_create_by!(github_user: github_user) do |user|
  user.github_id = github_user.github_id
  user.name = "Demo maintainer"
end
