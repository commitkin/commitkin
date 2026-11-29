module GitHub
  module API
    class JWTIssuer
      # GitHub rejects app tokens that live longer than ten minutes, and allows for clock drift.
      LEEWAY = 60.seconds
      LIFETIME = 8.minutes

      def initialize(app_id: Rails.application.config.x.github_app.id, private_key: default_private_key)
        @app_id = app_id
        @private_key = private_key
      end

      def token
        JWT.encode(payload, @private_key, "RS256")
      end

      private

      def payload
        now = Time.current
        { iat: (now - LEEWAY).to_i, exp: (now + LIFETIME).to_i, iss: @app_id }
      end

      def default_private_key
        pem = ENV.fetch("GITHUB_APP_PRIVATE_KEY")
        OpenSSL::PKey::RSA.new(pem.gsub('\n', "\n"))
      end
    end
  end
end
