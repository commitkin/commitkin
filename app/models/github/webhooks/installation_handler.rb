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
        installation = @payload[:installation]
        return if installation.blank?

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
        else
          raise "Unhandled installation action: #{@payload[:action]}"
        end
      end

      private

      def handle_installation_deleted(installation)
        installation_record = GitHubInstallation.find_by(github_id: installation[:id])
        if installation_record
          installation_record.destroy!
          Rails.logger.info "Deleted installation: #{installation[:id]}"
        else
          Rails.logger.info "Installation #{installation[:id]} not found for deletion"
        end
      end

      def handle_installation_created_or_updated(installation)
        record = GitHubInstallation.upsert_from_webhook!(installation)
        Rails.logger.info "Created/updated installation: #{installation[:id]}"
        RepositorySyncJob.perform_later(record)
      end

      def handle_installation_suspended(installation)
        record = GitHubInstallation.upsert_from_webhook!(installation)
        record.withdraw_pending_executions!
        Rails.logger.info "Suspended installation: #{installation[:id]}"
      end

      def handle_installation_unsuspended(installation)
        record = GitHubInstallation.upsert_from_webhook!(installation)
        RepositorySyncJob.perform_later(record)
        Rails.logger.info "Unsuspended installation: #{installation[:id]}"
      end
    end
  end
end
