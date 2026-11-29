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
        repository = Repository.find_from_webhook(@payload)
        return unless repository && @payload[:ref] == "refs/heads/#{repository.default_branch}"

        DiscoveryJob.perform_later(repository)
        repository.refresh_open_checks
      end
    end
  end
end
