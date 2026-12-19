class RetryStaleWebhooksJob < ActiveJob::Base
  queue_as :solid_queue_recurring
  after_perform { AppsignalFilter.ignore_maintenance(self) }

  def perform
    WebhookDelivery.retry_stale
  end
end
