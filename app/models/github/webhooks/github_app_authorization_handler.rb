module GitHub
  module Webhooks
    class GitHubAppAuthorizationHandler
      def self.handle(payload)
        new(payload).handle
      end

      def initialize(payload)
        @payload = payload
      end

      def handle
        sender = @payload.fetch(:sender)
        user = User.find_by(github_id: sender[:id])
        unless user
          Rails.logger.info "User #{sender[:login]} not found for authorization revocation"
          return
        end

        user.revoke_github_authorization!
        Rails.logger.info "Signed out user #{user.github_id} after GitHub app authorization was revoked"
      end
    end
  end
end
