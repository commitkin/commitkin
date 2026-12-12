module GitHub
  module Webhooks
    class PushHandler
      def self.handle(payload)
        new(payload).handle
      end

      def initialize(payload)
        @payload = payload
      end

      def handle
        repository = Repository.find_from_webhook(@payload) or return
        # Older queued deliveries only retained the repository ID.
        reported = @payload.dig(:repository, :default_branch) || repository.default_branch
        return unless reported.present? && @payload[:ref] == "refs/heads/#{reported}"

        if reported != repository.default_branch
          branch = repository.with_current_installation do
            repository.github_installation.with_rest_client { |api| repository.refresh_default_branch(api) }
          end
          return unless branch == reported
        end

        DiscoveryJob.perform_later(repository)
        repository.refresh_open_checks
      end
    end
  end
end
