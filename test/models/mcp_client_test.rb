require "test_helper"

class MCPClientTest < ActiveSupport::TestCase
  test "only the loopback port may vary across the registered callbacks" do
    registered = "http://127.0.0.1:54321/callback\nhttp://localhost/oauth/return"
    assert MCPClient.valid_redirect?(registered, "http://127.0.0.1:1/callback")
    assert MCPClient.valid_redirect?(registered, "http://localhost:65535/oauth/return")
    assert_not MCPClient.valid_redirect?("http://[::1]/callback", "http://[::1]:5000/callback")
    assert_not MCPClient.valid_redirect?(registered, "http://localhost:54321/callback")
    assert_not MCPClient.valid_redirect?(registered, "http://127.0.0.1:54321/oauth/return")
  end

  test "authorization requires an explicit port and an exact path" do
    %w[
      http://localhost/callback
      http://localhost:0/callback
      http://localhost:080/callback
      http://localhost:65536/callback
      http://localhost:abc/callback
      https://localhost:5000/callback
      http://localhost.example.org:5000/callback
      http://user@localhost:5000/callback
      http://localhost:5000/other
      http://localhost:5000/callback/
      http://localhost:5000/callback?extra=1
      http://localhost:5000/callback#extra
    ].each do |uri|
      assert_not MCPClient.valid_redirect?("http://localhost:5000/callback", uri), uri
    end
  end
end
