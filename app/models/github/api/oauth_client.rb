module GitHub
  module API
    class OAuthClient < Octokit::Client
      def initialize
        super(
          client_id: Rails.application.config.x.github_app.client_id,
          client_secret: ENV.fetch("GITHUB_APP_CLIENT_SECRET") { Rails.application.credentials.github_app.client_secret! },
          user_agent: USER_AGENT,
          connection_options: {
            request: {
              open_timeout: OPEN_TIMEOUT_SECONDS,
              timeout: REQUEST_TIMEOUT_SECONDS
            }
          }
        )
      end
    end
  end
end
