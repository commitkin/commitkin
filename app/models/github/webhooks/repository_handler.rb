module GitHub
  module Webhooks
    class RepositoryHandler
      UPSERT_ACTIONS = %w[renamed edited privatized publicized transferred].freeze

      def self.handle(payload)
        new(payload).handle
      end

      def initialize(payload)
        @payload = payload
      end

      def handle
        User::Access.expire_all
        case @payload[:action]
        when *UPSERT_ACTIONS
          handle_upsert
        when "deleted"
          handle_deleted
        when "archived", "unarchived"
          handle_archival
        else
          nil
        end
      end

      private

      def handle_upsert
        installation = find_installation
        return unless installation

        Repository.upsert_from_webhook!(repository_payload, installation)
        Rails.logger.info "Updated repository: #{repository_payload[:full_name]} (#{@payload[:action]})"
      end

      def handle_deleted
        repository = find_installation&.repositories&.find_by(github_id: repository_payload[:id])
        if repository
          repository.destroy!
          Rails.logger.info "Deleted repository: #{repository_payload[:full_name]}"
        end
      end

      def handle_archival
        repository = find_installation&.repositories&.find_by(github_id: repository_payload[:id])
        return unless repository

        repository.update!(archived: @payload[:action] == "archived")
      end

      def repository_payload
        @payload[:repository] || {}
      end

      def find_installation
        installation_id = @payload.dig(:installation, :id)
        return nil unless installation_id

        GitHubInstallation.find_by(github_id: installation_id)
      end
    end
  end
end
