require "test_helper"

class AnalyticsCounterTest < ActiveSupport::TestCase
  test "UTC midnight closes a counter and failed exports retry with the same payload" do
    travel_to Time.utc(2026, 12, 10) - 1.second
    AnalyticsCounter.record!("signed_in")
    counter = AnalyticsCounter.sole
    client = PosthogClient.new(ingestion_host: "https://capture.example", project_token: "test")
    counter.export!(client)
    assert_not counter.exported?

    travel 1.second
    AnalyticsCounter.record!("signed_in")
    assert_equal [ Date.new(2026, 12, 9), Date.new(2026, 12, 10) ], AnalyticsCounter.order(:day).pluck(:day)
    request = stub_request(:post, "https://capture.example/i/v0/e/").with(body: {
      api_key: "test", uuid: counter.id, event: "daily_signed_in", timestamp: "2026-12-09T00:00:00Z",
      properties: { count: 1, distinct_id: "commitkin-daily-totals", "$geoip_disable" => true, "$process_person_profile" => false }
    }).to_timeout.then.to_return_json(body: { status: "Ok" })
    assert_raises(Faraday::ConnectionFailed) { counter.export!(client) }
    2.times { counter.export!(client) }
    assert_requested request, times: 2
    assert_predicate counter.reload, :exported?
    assert_not AnalyticsCounter.order(:day).last.exported?
  end
end
