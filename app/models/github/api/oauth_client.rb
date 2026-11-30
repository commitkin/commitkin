module GitHub
  module API
    class OAuthClient < Octokit::Client
      def initialize
        super(
          client_id: Rails.application.config.x.github_app.client_id,
          client_secret: Rails.application.config.x.github_app.client_secret!,
          user_agent: USER_AGENT,
          connection_options: API.connection_options
        )
      end
    end
  end
end
