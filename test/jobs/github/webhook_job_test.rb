require "test_helper"

class GitHub::WebhookJobTest < ActiveJob::TestCase
  test "routes the delivery to its event's handler and marks it processed" do
    delivery = create(:webhook_delivery, event: "push", payload: { ref: "refs/heads/main" })

    assert_called_with(GitHub::Webhooks::PushHandler, :handle, [ { ref: "refs/heads/main" } ]) do
      GitHub::WebhookJob.perform_now(delivery)
    end
    assert delivery.reload.processed?
  end

  test "a processed delivery is not handled again" do
    delivery = create(:webhook_delivery, event: "push", processed_at: 1.minute.ago)

    assert_not_called(GitHub::Webhooks::PushHandler, :handle) { GitHub::WebhookJob.perform_now(delivery) }
  end

  test "retries the same delivery while an erasure is pending" do
    delivery = create(:webhook_delivery, event: "push")
    GitHub::Webhooks::PushHandler.stub(:handle, ->(_) { raise Erasure::Pending }) do
      assert_enqueued_with(job: GitHub::WebhookJob, args: [ delivery ]) { GitHub::WebhookJob.perform_now(delivery) }
    end
    assert_not delivery.reload.processed?
  end
end
