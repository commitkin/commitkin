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

  test "signed push deliveries store only routing data and clear it after processing" do
    raw = { "ref" => "refs/heads/main", "installation" => { "id" => 8 }, "repository" => { "id" => 9, "name" => "private", "default_branch" => "main" },
      "commits" => [ { "message" => "private", "author" => { "email" => "example@example.com" } } ] }
    delivery = WebhookDelivery.receive!(delivery_id: "new", event: "push", action: nil, payload: raw)
    assert_equal({ "ref" => "refs/heads/main", "repository" => { "id" => 9, "default_branch" => "main" }, "installation" => { "id" => 8 } }, delivery.payload)
    GitHub::WebhookJob.perform_now(delivery)
    assert_empty delivery.reload.payload
    legacy = create(:webhook_delivery, event: "push", payload: raw)
    processed = create(:webhook_delivery, event: "push", payload: raw, processed_at: 1.day.ago)
    WebhookDelivery.minimize_stored!
    assert_empty processed.reload.payload
    assert_equal({ "id" => 9, "default_branch" => "main" }, legacy.reload.payload.fetch("repository"))
    assert_not legacy.payload.key?("commits")
  end

  test "a late creation event for an erased installation cannot reimport the repository or owner" do
    installation = github_installations(:one)
    owner = installation.account
    Erasure.remove!(owner_id: owner.github_id, installation_number: installation.github_id, remote_removed: true)
    payload = { "action" => "created", "installation" => { "id" => installation.github_id, "account" => { "id" => owner.github_id, "login" => owner.login, "type" => "Organization" } } }
    assert_no_enqueued_jobs do
      assert_nil WebhookDelivery.receive!(delivery_id: "late", event: "installation", action: "created", payload:)
    end
    assert_empty WebhookDelivery.find_by!(delivery_id: "late").payload
    assert_not GitHubAccount.exists?(owner.id)
  end

  test "unprocessed deliveries from the last day are retried" do
    stale = create(:webhook_delivery, created_at: 1.hour.ago)
    create(:webhook_delivery)
    create(:webhook_delivery, created_at: 2.days.ago)
    create(:webhook_delivery, created_at: 1.hour.ago, processed_at: 1.hour.ago)

    assert_enqueued_jobs 1, only: GitHub::WebhookJob do
      WebhookDelivery.retry_stale
    end
    assert_enqueued_with(job: GitHub::WebhookJob, args: [ stale ])
  end

  test "processed deliveries older than two weeks are pruned" do
    old = create(:webhook_delivery, processed_at: 15.days.ago)
    recent = create(:webhook_delivery, processed_at: 1.day.ago)

    WebhookDelivery.prune

    assert_not WebhookDelivery.exists?(old.id)
    assert WebhookDelivery.exists?(recent.id)
  end
end
