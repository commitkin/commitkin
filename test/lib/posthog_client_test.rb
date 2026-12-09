require "test_helper"

class PosthogClientTest < ActiveSupport::TestCase
  test "capture sends only the counter and aggregate metadata" do
    client = PosthogClient.new(ingestion_host: "https://capture.example", project_token: "capture")
    id = SecureRandom.uuid
    now = Time.utc(2026, 12, 9)
    stub = stub_request(:post, "https://capture.example/i/v0/e/").with(body: {
      api_key: "capture", uuid: id, event: "daily_homepage_viewed", timestamp: now.iso8601,
      properties: { distinct_id: "commitkin-daily-totals", "$geoip_disable" => true,
        "$process_person_profile" => false, count: 3, referrer_category: "github" }
    }).to_return_json(body: { status: "Ok" })

    client.capture(id:, name: "daily_homepage_viewed", timestamp: now, properties: { count: 3, referrer_category: "github" })
    assert_requested stub
  end
end
