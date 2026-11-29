namespace :commitkin do
  namespace :pr_media do
    desc "Print a signed session cookie for a seeded user to capture signed-in pages (development only)"
    task session_cookie: :environment do
      abort "Development only" unless Rails.env.development?
      user = User.find_by(github_id: ENV.fetch("GITHUB_ID", 14_007)) || abort("Run bin/rails db:seed to create the seeded users")
      # The seeded user has no GitHub token, so grant it the local demo installations directly.
      user.access.prime(installations: GitHubInstallation.all, repositories: Repository.all)
      session = user.sessions.create!(user_agent: "PR media capture", ip_address: "127.0.0.1")
      name = Rails.configuration.x.authentication_cookie_name.to_s
      cookies = ActionDispatch::TestRequest.create(Rails.application.env_config).cookie_jar
      cookies.signed[name] = session.id
      puts({ name: name, value: cookies[name] }.to_json)
    end
  end
end
