module GitHub
  module API
    class AccessTokenRESTClient < Octokit::Client
      def initialize(access_token)
        super(
          access_token: access_token,
          user_agent: USER_AGENT,
          connection_options: API.connection_options
        )
      end
    end
  end
end
