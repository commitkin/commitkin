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

        user.destroy!
        Rails.logger.info "Deleted user #{user.github_user.login} after GitHub app authorization revoked"
      end

      private

      def find_user(sender)
        User.find_by(github_id: sender[:id])
      end
    end
  end
end
