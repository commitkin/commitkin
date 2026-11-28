module GitHub
  module API
    class JWTIssuer
      LEEWAY = 60 # seconds

      def initialize(app_id: Rails.application.config.x.github_app.id, private_key: default_private_key)
        @app_id = app_id
        @private_key = private_key
      end

      def token
        @token ||= JWT.encode(payload, @private_key, "RS256")
      end

      private

      def payload
        now = Time.now.to_i

        {
          iat: now - LEEWAY,
          exp: now + max_token_lifetime,
          iss: @app_id
        }
      end

      def max_token_lifetime
        8 * 60 # 8 minutes
      end

      def default_private_key
        pem = ENV.fetch("GITHUB_APP_PRIVATE_KEY") { Rails.application.credentials.github_app.private_key! }
        OpenSSL::PKey::RSA.new(pem.gsub('\n', "\n"))
      end
    end
  end
end
