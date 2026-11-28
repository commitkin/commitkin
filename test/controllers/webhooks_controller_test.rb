require "test_helper"

class WebhooksControllerTest < ActionDispatch::IntegrationTest
  test "github enqueues job for installation deleted" do
    payload_hash = {
      "action" => "deleted",
      "installation" => { "id" => 123 }
    }
    payload = payload_hash.to_json
    secret = ENV.fetch("GITHUB_APP_WEBHOOK_SECRET")

    headers = github_headers(payload, secret:, event: "installation", delivery_id: "abc-123")

    post webhooks_github_url, params: payload, headers: headers

    assert_response :ok
    assert_equal 1, enqueued_jobs.size

    enqueued_job = enqueued_jobs.last
    assert_not_nil enqueued_job
    assert_equal GitHub::WebhookJob, enqueued_job[:job]

    args = enqueued_job[:args].first.deep_dup
    payload_arg = args["payload"]
    payload_arg.delete("_aj_symbol_keys")
    payload_arg["installation"]&.delete("_aj_symbol_keys")

    assert_equal "installation", args["event"]
    assert_equal payload_hash, payload_arg
    assert_equal "abc-123", args["delivery_id"]
  end

  test "handles binary-encoded payload by converting to UTF-8" do
    payload_hash = {
      "action" => "opened",
      "pull_request" => { "number" => 123 }
    }
    payload = payload_hash.to_json.force_encoding("ASCII-8BIT")
    secret = ENV.fetch("GITHUB_APP_WEBHOOK_SECRET")

    headers = github_headers(payload, secret:, event: "pull_request", delivery_id: "test-123")

    assert_nothing_raised do
      post webhooks_github_url, params: payload, headers: headers
    end

    assert_response :ok
    assert_equal 1, enqueued_jobs.size
  end

  private

  def github_headers(payload, secret:, event:, delivery_id:)
    signature = "sha256=" + OpenSSL::HMAC.hexdigest(OpenSSL::Digest.new("sha256"), secret, payload)

    {
      "X-GitHub-Event" => event,
      "X-GitHub-Delivery" => delivery_id,
      "X-Hub-Signature-256" => signature,
      "CONTENT_TYPE" => "application/json"
    }
  end
end
