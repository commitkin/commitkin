module GitHub
  module API
    class AccessTokenRESTClient < Octokit::Client
      def initialize(access_token)
        super(
          access_token: access_token,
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
