require "test_helper"

class WebhooksControllerTest < ActionDispatch::IntegrationTest
  test "a signed delivery is stored once and processed in the background" do
    payload = { action: "deleted", installation: { id: 123 } }.to_json

    assert_difference "WebhookDelivery.count", 1 do
      assert_enqueued_jobs 1, only: GitHub::WebhookJob do
        2.times { post webhooks_github_url, params: payload, headers: github_headers(payload, event: "installation", delivery_id: "abc-123") }
      end
    end

    assert_response :ok
    delivery = WebhookDelivery.find_by!(delivery_id: "abc-123")
    assert_equal "installation", delivery.event
    assert_equal "deleted", delivery.action
    assert_equal({ "action" => "deleted", "installation" => { "id" => 123 } }, delivery.payload)
  end

  test "a binary-encoded payload is read as UTF-8" do
    payload = { action: "opened", number: 123 }.to_json.force_encoding("ASCII-8BIT")

    post webhooks_github_url, params: payload, headers: github_headers(payload, event: "pull_request", delivery_id: "test-123")

    assert_response :ok
    assert WebhookDelivery.exists?(delivery_id: "test-123")
  end

  test "an unsigned or wrongly signed delivery is rejected" do
    payload = { action: "opened" }.to_json
    headers = github_headers(payload, event: "pull_request", delivery_id: "forged").merge("X-Hub-Signature-256" => "sha256=#{"0" * 64}")

    post webhooks_github_url, params: payload, headers: headers
    assert_response :unauthorized

    post webhooks_github_url, params: payload, headers: headers.except("X-Hub-Signature-256")
    assert_response :unauthorized
    assert_not WebhookDelivery.exists?(delivery_id: "forged")
  end

  test "a delivery without event or delivery headers is a bad request" do
    payload = { action: "opened" }.to_json

    post webhooks_github_url, params: payload, headers: github_headers(payload, event: "pull_request", delivery_id: "x").except("X-GitHub-Event")
    assert_response :bad_request

    post webhooks_github_url, params: payload, headers: github_headers(payload, event: "pull_request", delivery_id: "x").except("X-GitHub-Delivery")
    assert_response :bad_request
  end

  test "an event Commitkin does not subscribe to is acknowledged and dropped" do
    payload = { action: "member_added" }.to_json

    assert_no_difference "WebhookDelivery.count" do
      post webhooks_github_url, params: payload, headers: github_headers(payload, event: "organization", delivery_id: "org-1")
    end
    assert_response :no_content
  end

  test "malformed JSON is a bad request" do
    payload = "{not json"

    post webhooks_github_url, params: payload, headers: github_headers(payload, event: "push", delivery_id: "bad-json")

    assert_response :bad_request
  end

  test "oversized webhook payloads are rejected before parsing" do
    payload = "a" * (MCPRequestLimit::WEBHOOK_MAX_BYTES + 1)

    assert_no_difference "WebhookDelivery.count" do
      post webhooks_github_url, params: payload, headers: { "CONTENT_TYPE" => "application/json" }
    end

    assert_response :content_too_large
    assert_equal "no-store", response.headers["Cache-Control"]
  end

  private

  def github_headers(payload, event:, delivery_id:)
    signature = "sha256=" + OpenSSL::HMAC.hexdigest("SHA256", Rails.configuration.x.github_app.webhook_secret, payload)
    { "X-GitHub-Event" => event, "X-GitHub-Delivery" => delivery_id, "X-Hub-Signature-256" => signature, "CONTENT_TYPE" => "application/json" }
  end
end
