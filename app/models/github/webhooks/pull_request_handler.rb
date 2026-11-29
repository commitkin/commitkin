module GitHub
  module Webhooks
    class PullRequestHandler
      def self.handle(payload)
        new(payload).handle
      end

      def initialize(payload)
        @payload = payload
      end

      def handle
        library = Repository.find_from_webhook(@payload)&.library
        PullRequestCheckJob.perform_later(library, @payload.fetch(:number)) if library
      end
    end
  end
end
