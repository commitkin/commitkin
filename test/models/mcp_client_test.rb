require "test_helper"

class McpClientTest < ActiveSupport::TestCase
  test "only Codex can append the callback ID for this MCP server" do
    assert McpClient.valid_redirect?("commitkin-codex", "http://127.0.0.1:59915/callback/wxckGCTHT31e")
    assert_not McpClient.valid_redirect?("commitkin-codex", "http://127.0.0.1:59915/callback/other")
    assert_not McpClient.valid_redirect?("commitkin-claude", "http://localhost:59915/callback/wxckGCTHT31e")
  end

  test "each client requires its registered loopback address and an explicit port" do
    assert McpClient.valid_redirect?("commitkin-codex", "http://127.0.0.1:1/callback")
    assert McpClient.valid_redirect?("commitkin-claude", "http://localhost:65535/callback")
    assert_not McpClient.valid_redirect?("commitkin-claude", "http://127.0.0.1:5000/callback")
    assert_not McpClient.valid_redirect?("unknown", "http://localhost:5000/callback")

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
      assert_not McpClient.valid_redirect?("commitkin-claude", uri), uri
    end
  end
end
