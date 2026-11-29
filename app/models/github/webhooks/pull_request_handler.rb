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
        Repository.find_from_webhook(@payload)&.libraries&.each do |library|
          PullRequestCheckJob.perform_later(library, @payload.fetch(:number))
        end
      end
    end
  end
end
