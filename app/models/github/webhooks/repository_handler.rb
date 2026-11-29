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
        end
      end

      private

      def handle_upsert
        installation = GitHubInstallation.find_from_webhook(@payload) or return

        Repository.upsert_from_payload!(repository_payload, installation)
        Rails.logger.info "Updated repository: #{repository_payload[:full_name]} (#{@payload[:action]})"
      end

      def handle_deleted
        repository = find_repository or return

        repository.destroy!
        Rails.logger.info "Deleted repository: #{repository_payload[:full_name]}"
      end

      def handle_archival
        find_repository&.update!(archived: @payload[:action] == "archived")
      end

      def find_repository
        GitHubInstallation.find_from_webhook(@payload)&.repositories&.find_by(github_id: repository_payload[:id])
      end

      def repository_payload
        @payload.fetch(:repository)
      end
    end
  end
end
