class PruneMCPCredentialsJob < ActiveJob::Base
  queue_as :solid_queue_recurring
  after_perform { AppsignalFilter.ignore_maintenance(self) }

  def perform
    MCPClient.prune
  end
end
