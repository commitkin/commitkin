namespace :commitkin do
  namespace :github do
    desc "Re-read every installation of the GitHub App and its repositories, for example after missed webhooks"
    task sync: :environment do
      GitHub::API::BearerTokenRESTClient.new.find_app_installations.each do |payload|
        installation = GitHubInstallation.upsert_from_webhook!(payload.to_attrs)
        installation.sync_repositories
        puts "#{installation.account.login}: #{installation.suspended? ? "suspended" : "#{installation.repositories.count} repositories"}"
      end
      User::Access.expire_all
    end
  end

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
