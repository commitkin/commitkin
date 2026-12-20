module GitHub
  module Webhooks
    class InstallationHandler
      def self.handle(payload)
        new(payload).handle
      end

      def initialize(payload)
        @payload = payload
      end

      def handle
        installation = @payload.fetch(:installation)
        User::Access.expire_all

        case @payload[:action]
        when "deleted"
          handle_installation_deleted(installation)
        when "created", "new_permissions_accepted"
          handle_installation_created_or_updated(installation)
        when "suspend"
          handle_installation_suspended(installation)
        when "unsuspend"
          handle_installation_unsuspended(installation)
        end
      end

      private

      def handle_installation_deleted(installation)
        owner_id = installation.dig(:account, :id) || GitHubInstallation.find_by(github_id: installation[:id])&.account&.github_id
        return unless owner_id

        current = GitHubAccount.find_by(github_id: owner_id)&.installation
        return if current && current.github_id != installation[:id]

        Erasure.remove!(owner_id:, installation_number: installation.fetch(:id), remote_removed: true)
      end

      def handle_installation_created_or_updated(installation)
        record = GitHubInstallation.upsert_from_payload!(installation)
        return unless record

        if @payload[:action] == "created" && record.previously_new_record?
          AnalyticsCounter.measure { AnalyticsCounter.record!("installation_created") }
        end
        RepositorySyncJob.perform_later(record)
      end

      def handle_installation_suspended(installation)
        record = GitHubInstallation.upsert_from_payload!(installation)
        record&.withdraw_pending_executions!
      end

      def handle_installation_unsuspended(installation)
        record = GitHubInstallation.upsert_from_payload!(installation)
        RepositorySyncJob.perform_later(record) if record
      end
    end
  end
end
