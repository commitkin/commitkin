module GitHub
  module Webhooks
    class InstallationRepositoriesHandler
      def self.handle(payload)
        new(payload).handle
      end

      def initialize(payload)
        @payload = payload
      end

      def handle
        User::Access.expire_all
        case @payload[:action]
        when "added"
          handle_repositories_added
        when "removed"
          handle_repositories_removed
        end
      end

      private

      # The payload omits each repository's default branch, so a sync reads it and then scans lockfiles.
      def handle_repositories_added
        installation = GitHubInstallation.find_from_webhook(@payload) or return

        @payload.fetch(:repositories_added).each do |repository_payload|
          Repository.upsert_from_payload!(repository_payload, installation)
          Rails.logger.info "Added repository: #{repository_payload[:full_name]} to installation #{installation.github_id}"
        end
        RepositorySyncJob.perform_later(installation) if installation.active?
      end

      def handle_repositories_removed
        installation = GitHubInstallation.find_from_webhook(@payload) or return

        @payload.fetch(:repositories_removed).each do |repository_payload|
          repository = installation.repositories.find_by(github_id: repository_payload[:id])
          if repository
            repository.destroy!
            Rails.logger.info "Removed repository: #{repository_payload[:full_name]} from installation #{installation.github_id}"
          end
        end
      end
    end
  end
end
