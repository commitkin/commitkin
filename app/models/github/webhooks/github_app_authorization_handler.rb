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
        return unless @payload[:action] == "revoked"
        Erasure.with_owner(sender.fetch(:id)) do
          erasure = Erasure.unfinished.lock.find_by(owner_key: Erasure.key(:owner, sender[:id]))
          if erasure&.grant_token?
            return if grant_active?(erasure.grant_token)
            erasure.update!(grant_token: nil)
            ErasureJob.perform_later(erasure)
          else
            user = User.find_by(github_id: sender[:id]) or return
            if user.github_access_token? && Erasure.where(owner_key: Erasure.key(:owner, sender[:id])).where.not(user_record_id: nil).exists?
              return if grant_active?(user.github_access_token)
            end
            user.revoke_github_authorization!
          end
        end
      end

      private

      # A delayed revocation can arrive after the same person has authorized a new grant.
      def grant_active?(token)
        GitHub::API::OAuthClient.new.check_token(token)
        true
      rescue Octokit::NotFound
        false
      end
    end
  end
end
