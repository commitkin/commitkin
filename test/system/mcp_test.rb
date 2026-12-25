require "application_system_test_case"

class MCPSystemTest < ApplicationSystemTestCase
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
      assert_text "[mcp_servers.commitkin]"
      find("summary", text: I18n.t("mcp_guide.show.claude")).click
      assert_text "claude mcp add --transport http commitkin"
    end

    redirect_uri = "#{URI(page.current_url).origin}/up"
    session = ActionDispatch::Integration::Session.new(Rails.application)
    session.get "/.well-known/oauth-protected-resource/mcp"
    scope = session.response.parsed_body.fetch("scopes_supported").join(" ")
    session.post oauth_register_path, params: { client_name: "Example", redirect_uris: [ redirect_uri ],
      scope:, token_endpoint_auth_method: "none" }, as: :json
    assert_equal 201, session.response.status
    client_id = session.response.parsed_body.fetch("client_id")
    connection = I18n.t!("mcp.connection_label", name: "Example", id: client_id.last(8))
    verifier = SecureRandom.urlsafe_base64(48)
    visit oauth_authorize_path(client_id:, redirect_uri:, response_type: "code", state: "sample",
      resource: MCPClient.resource, scope:, code_challenge_method: "S256",
      code_challenge: Doorkeeper::AccessGrant.generate_code_challenge(verifier))
    assert_text connection
    assert_unchecked_field "diagnostics"
    check "diagnostics"
    click_button I18n.t("mcp_authorizations.new.approve")
    assert_current_path "/up", ignore_query: true
    code = Rack::Utils.parse_query(URI(page.current_url).query).fetch("code")

    visit account_path
    within "#mcp-connections" do
      assert_text connection
      assert_text I18n.t("accounts.connection.no_activity")
      find("summary", text: I18n.t("accounts.connection.add_name")).click
      fill_in MCPConnection.human_attribute_name(:name), with: "Work MacBook"
      click_button I18n.t("accounts.connection.save")
      assert_text "Work MacBook"
      assert_selector "time[data-localized]", count: 1
    end

    session.post oauth_token_path, params: { grant_type: "authorization_code", client_id:, redirect_uri:,
      resource: MCPClient.resource, code:, code_verifier: verifier }
    assert_equal 200, session.response.status

    visit account_path
    within "#mcp-connections" do
      assert_text connection
      assert_text I18n.t("accounts.connection.details")
      find("summary", text: I18n.t("accounts.connection.rename")).click
      fill_in MCPConnection.human_attribute_name(:name), with: ""
      click_button I18n.t("accounts.connection.save")
      assert_no_text "Work MacBook"
      accept_confirm I18n.t!("accounts.connection.confirm", connection:) do
        click_button I18n.t("accounts.connection.revoke")
      end
    end
    assert_text I18n.t("accounts.show.empty")
    assert_empty user.active_mcp_connections
  end
end
