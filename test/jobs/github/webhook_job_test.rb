require "test_helper"

class GitHub::WebhookJobTest < ActiveJob::TestCase
  test "ignores unsubscribed event" do
    payload = { action: "test" }

    assert_no_difference "WebhookDelivery.count" do
      GitHub::WebhookJob.perform_now(
        event: "unknown",
        payload:,
        delivery_id: "test-delivery-789"
      )
    end
  end

  test "marks delivery as processed" do
    payload = {
      action: "created",
      installation: {
        id: 123,
        account: {
          id: 200_000_123,
          node_id: "O_kgDOAA0123",
          login: "test-org",
          type: "Organization",
          avatar_url: "https://avatars.githubusercontent.com/u/200000123?v=4"
        },
        html_url: "https://github.com/organizations/test-org/settings/installations/123",
        access_tokens_url: "https://api.github.com/app/installations/123/access_tokens",
        repository_selection: "all",
        permissions: {},
        created_at: Time.current,
        updated_at: Time.current
      }
    }

    GitHub::WebhookJob.perform_now(
      event: "installation",
      payload:,
      delivery_id: "test-delivery-processed"
    )

    delivery = WebhookDelivery.find_by(delivery_id: "test-delivery-processed")
    assert_not_nil delivery
    assert delivery.processed?
  end

  test "skips processing if delivery already processed" do
    payload = {
      action: "created",
      installation: {
        id: 123,
        account: {
          id: 200_000_123,
          node_id: "O_kgDOAA0123",
          login: "test-org",
          type: "Organization",
          avatar_url: "https://avatars.githubusercontent.com/u/200000123?v=4"
        },
        html_url: "https://github.com/organizations/test-org/settings/installations/123",
        access_tokens_url: "https://api.github.com/app/installations/123/access_tokens",
        repository_selection: "all",
        permissions: {},
        created_at: Time.current,
        updated_at: Time.current
      }
    }
    delivery_id = "test-delivery-skip"

    GitHub::WebhookJob.perform_now(
      event: "installation",
      payload:,
      delivery_id: delivery_id
    )

    assert_no_difference("GitHubInstallation.count") do
      GitHub::WebhookJob.perform_now(
        event: "installation",
        payload:,
        delivery_id: delivery_id
      )
    end
  end

  test "enqueues backfill job for installation created" do
    payload = {
      action: "created",
      installation: {
        id: 1_234,
        account: {
          id: 200_000_234,
          node_id: "O_kgDOAA0234",
          login: "org",
          type: "Organization",
          avatar_url: "https://avatars.githubusercontent.com/u/200000234?v=4"
        },
        html_url: "https://github.com/org",
        access_tokens_url: "https://api.github.com/app/installations/1234/access_tokens",
        repository_selection: "all",
        permissions: {},
        created_at: Time.current,
        updated_at: Time.current
      }
    }

    assert_enqueued_with(job: RepositorySyncJob) do
      GitHub::WebhookJob.perform_now(
        event: "installation",
        payload:,
        delivery_id: "test-delivery-backfill"
      )
    end
  end
end
