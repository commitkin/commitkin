module GitHub
  module Webhooks
    class InstallationTargetHandler
      def self.handle(payload)
        new(payload).handle
      end

      def initialize(payload)
        @payload = payload
      end

      def handle
        return unless @payload[:action] == "renamed"

        account = GitHubAccount.find_by(github_id: @payload.dig(:account, :id))
        return unless account

        account.update!(login: @payload.dig(:account, :login))
        User::Access.expire_all
      end
    end
  end
end
