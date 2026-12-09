require "test_helper"

class PosthogClientTest < ActiveSupport::TestCase
  setup do
    @client = PosthogClient.new(ingestion_host: "https://capture.example", project_token: "capture",
      api_host: "https://api.example", project_id: "71", person_api_key: "deletion")
  end

  test "retried events use the same UUID, time and allowlisted properties" do
    event_id = SecureRandom.uuid
    now = Time.current
    stub = stub_request(:post, "https://capture.example/i/v0/e/").with(body: {
      api_key: "capture", uuid: event_id, event: "package_registered", timestamp: now.iso8601(6),
      properties: { distinct_id: "opaque", "$geoip_disable" => true }
    }).to_return_json(body: { status: "Ok" })
    2.times { @client.capture(id: event_id, name: "package_registered", distinct_id: "opaque", properties: {}, timestamp: now) }
    assert_requested stub, times: 2
  end

  test "deletion requests removal of linked persons and events by opaque ID" do
    deletion = stub_request(:post, "https://api.example/api/projects/71/persons/bulk_delete/").with(
      headers: { "Authorization" => "Bearer deletion" }, body: { distinct_ids: %w[person browser], delete_events: true }
    ).to_return_json(status: 202, body: { deletion_errors: [] })
    @client.delete_people(%w[person browser])
    assert_requested deletion
  end
end
