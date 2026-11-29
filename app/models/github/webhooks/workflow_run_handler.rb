module GitHub
  module Webhooks
    class WorkflowRunHandler
      def self.handle(payload)
        new(payload).handle
      end

      def initialize(payload)
        @payload = payload
      end

      # A run that ends without reporting can never report, so its execution is settled now.
      def handle
        return unless @payload[:action] == "completed"

        repository = Repository.find_from_webhook(@payload) or return
        execution = repository.executions.find_by(workflow_run_id: @payload.dig(:workflow_run, :id))
        execution.finish!("incomplete", "workflow_ended") if execution&.pending?
      end
    end
  end
end
