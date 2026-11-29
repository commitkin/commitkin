module GitHub
  module API
    class BearerTokenRESTClient < Octokit::Client
      def initialize
        super(
          bearer_token: JWTIssuer.new.token,
          user_agent: USER_AGENT,
          connection_options: API.connection_options
        )
      end
    end
  end
end
