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
          personal = installation_record.personal?
          installation_record.destroy!

          if personal
            GitHubUser.find(installation_record.account_id).authenticated_users.find_each(&:destroy!)
          end

          Rails.logger.info "Deleted installation: #{installation[:id]}"
        else
          Rails.logger.info "Installation #{installation[:id]} not found for deletion"
        end
      end

      def handle_installation_created_or_updated(installation)
        GitHub::InstallationLookup.new(installation[:id]).upsert(installation)
        Rails.logger.info "Created/updated installation: #{installation[:id]}"
        RepositorySyncJob.perform_later(GitHubInstallation.find_by!(github_id: installation[:id]))
      end

      def handle_installation_suspended(installation)
        record = GitHub::InstallationLookup.new(installation[:id]).upsert(installation)
        record&.withdraw_pending_enrollments!
        Rails.logger.info "Suspended installation: #{installation[:id]}"
      end

      def handle_installation_unsuspended(installation)
        installation_record = GitHubInstallation.find_by!(github_id: installation[:id])

        GitHub::InstallationLookup.new(installation[:id]).upsert(installation)
        installation_record.reload

        RepositorySyncJob.perform_later(installation_record)

        Rails.logger.info "Unsuspended installation: #{installation[:id]}"
      end
    end
  end
end
