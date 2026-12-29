module GitHub
  module Webhooks
    class RepositoryHandler
      UPSERT_ACTIONS = %w[renamed edited privatized publicized transferred].freeze
      VISIBILITY_ACTIONS = %w[privatized publicized transferred].freeze

      def self.handle(payload)
        new(payload).handle
      end

      def initialize(payload)
        @payload = payload
      end

      def handle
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
        installation = GitHubInstallation.find_from_webhook(@payload)
        expire_access = access_changed_by_upsert?(installation)
        Repository.upsert_from_payload!(repository_payload, installation) if installation
        User::Access.expire_all if expire_access
      end

      def handle_deleted
        User::Access.expire_all
        repository = find_repository or return

        repository.destroy!
      end

      def handle_archival
        User::Access.expire_all
        find_repository&.update!(archived: @payload[:action] == "archived")
      end

      def access_changed_by_upsert?(installation)
        return true if VISIBILITY_ACTIONS.include?(@payload[:action])
        return false unless @payload[:action] == "edited"

        # Internal and private share one flag, so only public-to-public edits are unambiguous.
        public_repo = repository_payload[:visibility] ? repository_payload[:visibility] == "public" : repository_payload[:private] == false
        return true unless installation && public_repo

        !installation.repositories.exists?(github_id: repository_payload[:id], private: false)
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
