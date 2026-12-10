require "test_helper"

class RemoteIpTest < ActionDispatch::IntegrationTest
  test "conflicting client IP headers return an empty bad request on the homepage and health check" do
    headers = { "Client-IP" => "192.0.2.1", "X-Forwarded-For" => "192.0.2.2" }

    [ root_path, rails_health_check_path ].each do |path|
      get path, headers: headers
      assert_response :bad_request
      assert_empty response.body
    end
  end

  test "the homepage accepts consistent or absent client IP headers" do
    get root_path, headers: { "Client-IP" => "192.0.2.1", "X-Forwarded-For" => "192.0.2.1" }
    assert_response :ok

    get root_path
    assert_response :ok
  end
end
