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
        case @payload[:action]
        when "added"
          handle_repositories_added
        when "removed"
          handle_repositories_removed
        else
          raise "Unhandled installation_repositories action: #{@payload[:action]}"
        end
      end

      private

      def handle_repositories_added
        installation = find_installation
        return unless installation

        repositories_added = @payload[:repositories_added]

        repositories_added.each do |repository_payload|
          Repository.upsert_from_webhook!(repository_payload, installation)
          repository = installation.repositories.find_by(github_id: repository_payload[:id])
          DiscoveryJob.perform_later(repository) if repository && installation.active?
          Rails.logger.info "Added repository: #{repository_payload[:full_name]} to installation #{installation.github_id}"
          Rails.event.notify(
            "webhooks.github.installation_repositories.repository_added",
            distinct_id: "installation_#{installation.github_id}",
            installation_id: installation.github_id,
            repository_id: repository_payload[:id],
            repository_full_name: repository_payload[:full_name]
          )
        end
        RepositorySyncJob.perform_later(installation) if repositories_added.any? { |repo| repo[:default_branch].blank? }
      end

      def handle_repositories_removed
        installation = find_installation
        return unless installation

        repositories_removed = @payload[:repositories_removed]

        repositories_removed.each do |repository_payload|
          repository = installation.repositories.find_by(github_id: repository_payload[:id])
          if repository
            repository.destroy!
            Rails.logger.info "Removed repository: #{repository_payload[:full_name]} from installation #{installation.github_id}"
            Rails.event.notify(
              "webhooks.github.installation_repositories.repository_removed",
              distinct_id: "installation_#{installation.github_id}",
              installation_id: installation.github_id,
              repository_id: repository_payload[:id],
              repository_full_name: repository_payload[:full_name]
            )
          end
        end
      end

      def find_installation
        installation_id = @payload.dig(:installation, :id)
        return nil unless installation_id

        GitHubInstallation.find_by(github_id: installation_id)
      end
    end
  end
end
