require "test_helper"

class ResendClientTest < ActiveSupport::TestCase
  test "authenticates idempotent plain text delivery and excludes the request from errors" do
    client = ResendClient.new(api_key: "test-key")
    stub_request(:post, "https://api.resend.com/emails").with(
      headers: { "Authorization" => "Bearer test-key", "Idempotency-Key" => "key-1" },
      body: { from: "from@example.org", to: [ "to@example.org" ], subject: "Test", text: "Message" }
    ).to_return_json(status: 403, body: { message: "Sender not verified" })

    error = assert_raises(Faraday::ForbiddenError) do
      client.send_email(from: "from@example.org", to: "to@example.org", subject: "Test", text: "Message", idempotency_key: "key-1")
    end
    assert_not_includes error.response, :request
  end
end
