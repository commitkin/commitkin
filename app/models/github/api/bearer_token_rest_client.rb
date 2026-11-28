module GitHub
  module API
    class BearerTokenRESTClient < Octokit::Client
      def initialize
        super(
          bearer_token: JWTIssuer.new.token,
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
