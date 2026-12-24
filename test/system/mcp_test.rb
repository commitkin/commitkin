require "application_system_test_case"

class McpSystemTest < ApplicationSystemTestCase
  test "approve diagnostic excerpts and disconnect the agent from account settings" do
    user = users(:one)
    stub_github_access(user, repositories: [])
    sign_in_via_github(user)
    page.current_window.resize_to(1280, 800)
    within(".site-header__desktop") { click_link "MCP" }
    assert_current_path mcp_guide_path
    assert_selector ".site-header__desktop a[aria-current=page]", text: "MCP"
    within("#connected") do
      find("summary", text: I18n.t("mcp_guide.show.codex")).click
      assert_text "commitkin-codex"
      find("summary", text: I18n.t("mcp_guide.show.claude")).click
      assert_text "commitkin-claude"
    end

    server = URI(page.current_url)
    redirect_uri = "#{server.origin}/up"
    stub_const(McpClient, :CLIENTS, { "example" => [ "Example", "http://#{server.host}/up" ] }) do
      verifier = SecureRandom.urlsafe_base64(48)
      visit oauth_authorize_path(client_id: "example", redirect_uri:, response_type: "code", state: "sample",
        resource: McpClient.resource, scope: McpClient::SCOPES.join(" "), code_challenge_method: "S256",
        code_challenge: Doorkeeper::AccessGrant.generate_code_challenge(verifier))
      assert_unchecked_field "diagnostics"
      check "diagnostics"
      click_button I18n.t("mcp_authorizations.new.approve")
      assert_current_path "/up", ignore_query: true
      code = Rack::Utils.parse_query(URI(page.current_url).query).fetch("code")

      visit account_path
      within "#mcp-connections" do
        assert_text "Example"
        assert_button I18n.t("accounts.show.revoke")
      end

      session = ActionDispatch::Integration::Session.new(Rails.application)
      session.post oauth_token_path, params: { grant_type: "authorization_code", client_id: "example", redirect_uri:,
        resource: McpClient.resource, code:, code_verifier: verifier }
      assert_equal 200, session.response.status
    end

    visit account_path
    within "#mcp-connections" do
      assert_text "Example"
      assert_text I18n.t("accounts.show.details")
      accept_confirm { click_button I18n.t("accounts.show.revoke") }
    end
    assert_text I18n.t("accounts.show.empty")
    assert_empty user.mcp_connections
  end
end
