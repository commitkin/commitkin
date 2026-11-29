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
        sender = @payload[:sender]
        user = find_user(sender)
        unless user
          Rails.logger.info "User #{sender[:login] || sender[:id]} not found for authorization revocation"
          return
        end

        user.revoke_github_authorization!
        Rails.logger.info "Signed out user #{user.github_id} after GitHub app authorization was revoked"
      end

      private

      def find_user(sender)
        User.find_by(github_id: sender[:id])
      end
    end
  end
end
