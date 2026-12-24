require "test_helper"

class MCPGuideControllerTest < ActionDispatch::IntegrationTest
  test "the public guide links to both servers without a Commitkin install" do
    host! PublicHosts::MARKETING
    get mcp_guide_path

    assert_response :success
    assert_select "link[rel=canonical][href=?]", "https://www.commitkin.com/mcp-server"
    assert_select "meta[name=description][content=?]", I18n.t("mcp_guide.show.description")
    assert_select "main h1", I18n.t("mcp_guide.show.heading")
    assert_select "main a[href*='/cli'], main .cli-guide", count: 0
    assert_select "#public" do
      assert_select "code", text: "https://app.commitkin.com/mcp/public"
      assert_select "a[href=?]", finding_path("chrono")
    end
    assert_select "#connected" do
      assert_select "code", text: "https://app.commitkin.com/mcp"
      assert_select "code", text: /mcp_servers.commitkin/
      assert_select "code", text: "codex mcp logout commitkin"
      assert_select "code", text: "[mcp_servers.commitkin.oauth]"
      assert_select "code", text: "codex mcp login commitkin"
      assert_select "code", text: /claude mcp add --transport http commitkin /
      assert_select "code", text: /callback|client[-_]id/, count: 0
      assert_select "a[href=?]", "https://app.commitkin.com/account#mcp-connections"
    end
    assert_select "footer a[href=?]", mcp_guide_path, text: "MCP"
  end

  test "public-only rollout keeps anonymous setup and omits repository claims" do
    # Load routes before the temporary flag can exclude the OAuth endpoints.
    guide_path = mcp_guide_path
    Rails.configuration.x.stub(:mcp_connected, false) do
      get guide_path
      assert_response :success
      assert_select "#public"
      assert_select "#connected", count: 0
      get root_path
      assert_select "#mcp", text: I18n.t("home.show.mcp.public")
      assert_select "section[aria-labelledby=mcp] .agent-example", count: 0
    end
  end
end
