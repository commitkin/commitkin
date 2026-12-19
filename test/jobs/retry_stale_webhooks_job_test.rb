require "test_helper"

class RetryStaleWebhooksJobTest < ActiveJob::TestCase
  test "retries stale deliveries" do
    assert_called(WebhookDelivery, :retry_stale) { RetryStaleWebhooksJob.perform_now }
  end
end
