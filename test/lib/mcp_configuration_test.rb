require "test_helper"

class MCPConfigurationTest < ActiveSupport::TestCase
  test "Codex uses its default callback and read access only" do
    config = TomlRB.parse(Rails.root.join(".codex/config.toml").read)

    assert_equal({
      "url" => MCPClient.resource,
      "scopes" => [ MCPClient::READ ]
    }, config.fetch("mcp_servers").fetch("commitkin"))
  end

  test "shared MCP configuration requests read access without pinning a client identity" do
    config = JSON.parse(Rails.root.join(".mcp.json").read)

    assert_equal({
      "type" => "http",
      "url" => MCPClient.resource,
      "oauth" => { "scopes" => MCPClient::READ }
    }, config.fetch("mcpServers").fetch("commitkin"))
  end
end
