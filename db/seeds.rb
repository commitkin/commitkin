return unless Rails.env.development?

User.find_or_create_by!(github_id: 14_007) do |user|
  user.login = "demo"
  user.name = "Demo maintainer"
end
