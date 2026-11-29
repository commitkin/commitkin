require "test_helper"

class WebhookDeliveryTest < ActiveSupport::TestCase
  test "a redelivered id is stored and enqueued only once" do
    assert_difference "WebhookDelivery.count", 1 do
      assert_enqueued_jobs 1, only: GitHub::WebhookJob do
        assert WebhookDelivery.receive!(delivery_id: "d-1", event: "push", action: nil, payload: { "ref" => "x" })
        assert_nil WebhookDelivery.receive!(delivery_id: "d-1", event: "push", action: nil, payload: { "ref" => "x" })
      end
    end
  end

  test "unprocessed deliveries from the last day are retried" do
    stale = WebhookDelivery.create!(delivery_id: "stale", event: "push", payload: {}, created_at: 1.hour.ago)
    WebhookDelivery.create!(delivery_id: "fresh", event: "push", payload: {})
    WebhookDelivery.create!(delivery_id: "abandoned", event: "push", payload: {}, created_at: 2.days.ago)
    WebhookDelivery.create!(delivery_id: "done", event: "push", payload: {}, created_at: 1.hour.ago, processed_at: 1.hour.ago)

    assert_enqueued_jobs 1, only: GitHub::WebhookJob do
      WebhookDelivery.retry_stale
    end
    assert_enqueued_with(job: GitHub::WebhookJob, args: [ stale ])
  end

  test "processed deliveries older than two weeks are pruned" do
    old = WebhookDelivery.create!(delivery_id: "old", event: "push", payload: {}, processed_at: 15.days.ago)
    recent = WebhookDelivery.create!(delivery_id: "recent", event: "push", payload: {}, processed_at: 1.day.ago)

    WebhookDelivery.prune

    assert_not WebhookDelivery.exists?(old.id)
    assert WebhookDelivery.exists?(recent.id)
  end
end
