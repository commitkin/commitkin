require "test_helper"

class MCPTest < ActionDispatch::IntegrationTest
  setup do
    host! PublicHosts::APP
    https!
    @user = users(:one)
    @client = oauth_applications(:example)
    @verifier = SecureRandom.urlsafe_base64(48)
    @authorization = { client_id: @client.uid, redirect_uri: @client.redirect_uri,
      code_challenge: Doorkeeper::AccessGrant.generate_code_challenge(@verifier), code_challenge_method: "S256",
      response_type: "code", scope: MCPClient::SCOPES.join(" "), state: "example", resource: MCPClient.resource }
  end

  test "anonymous MCP handshake, discovery and tools stay public even with a browser session" do
    sign_in_as @user
    rpc("initialize", protocolVersion: "2025-11-25", capabilities: {}, clientInfo: { name: "example", version: "1" })
    assert_equal "commitkin", result.dig("serverInfo", "name")
    assert_not_called(FindingCatalog, :new) { rpc("tools/list") }
    assert_equal %w[search_findings get_finding], result["tools"].pluck("name")
    assert result["tools"].all? { it.dig("annotations", "readOnlyHint") }
    tool("search_findings", package: "click", downstream: "typer")
    assert_includes result.fetch("content").sole["text"], "1 result, page 1. Historical replays"
    assert_equal "click-typer", data["results"].sole["id"]
    tool("search_findings", query: "no-such-package")
    assert_includes result.fetch("content").sole["text"], "0 results, page 1."
    tool("get_finding", id: "click-typer")
    assert_equal "comparison_only", data["outcome"]
    assert_equal "https://www.commitkin.com/findings/click-typer", data["url"]
    tool("get_finding", id: "missing")
    assert result["isError"]
    tool("list_consumers", producer: "owner/example")
    assert response.parsed_body["error"] || result["isError"]
    tool("search_findings", page: 0)
    assert result["isError"]
    tool("search_findings", other: "unexpected")
    assert result["isError"]
  end

  test "a bodyless GET is handled by the stateless transport" do
    get mcp_public_path, headers: { "Accept" => "text/event-stream" }
    assert_response :method_not_allowed
    assert_equal "no-store", response.headers["Cache-Control"]
  end

  test "stateless discovery does not advertise or open subscription streams" do
    modern_rpc("server/discover")
    assert_response :success
    tools = result.fetch("capabilities").fetch("tools")
    assert_not tools["listChanged"]

    modern_rpc("subscriptions/listen")
    assert_response :not_found
    assert_equal(-32601, response.parsed_body.dig("error", "code"))
  end

  test "the protected resource challenges without accepting CLI credentials or cookies" do
    sign_in_as @user
    @token = @user.cli_sessions.issue!(device_name: "Laptop")
    rpc("tools/list")
    assert_response :unauthorized
    assert_includes response.headers["WWW-Authenticate"], "/.well-known/oauth-protected-resource/mcp"
    get "/.well-known/oauth-protected-resource/mcp"
    assert_equal MCPClient.resource, response.parsed_body["resource"]
    assert_equal MCPClient::SCOPES, response.parsed_body["scopes_supported"]
    get "/.well-known/oauth-authorization-server"
    assert_equal %w[S256], response.parsed_body["code_challenge_methods_supported"]
    assert_equal "https://app.commitkin.com/oauth/register", response.parsed_body["registration_endpoint"]
  end

  test "expired GitHub access returns to the authorization request after sign-in" do
    sign_in_as @user
    @user.forget_github_tokens!

    get oauth_authorize_path, params: @authorization

    assert_redirected_to new_session_path
    assert_equal request.url, session[:return_to_after_authenticating]
    assert_empty @user.mcp_grants
  end

  test "approval grants summaries by default and rotation immediately invalidates previous tokens" do
    tokens = connect
    assert_equal "commitkin:read", tokens["scope"]
    rpc("tools/list")
    assert_equal %w[search_findings get_finding list_consumers investigate_pr get_run], result["tools"].pluck("name")
    tool("get_failure_details", run: SecureRandom.uuid, execution: SecureRandom.uuid)
    assert response.parsed_body["error"] || result["isError"]
    refresh = { grant_type: "refresh_token", refresh_token: tokens["refresh_token"], client_id: @client.uid, resource: MCPClient.resource }
    post oauth_token_path, params: refresh.merge(scope: MCPClient::SCOPES.join(" "))
    assert_response :bad_request
    post oauth_token_path, params: refresh
    assert_response :success
    replacement = response.parsed_body
    assert_not_equal tokens.fetch("refresh_token"), replacement.fetch("refresh_token")
    rpc("tools/list")
    assert_response :unauthorized
    post oauth_token_path, params: refresh
    assert_response :bad_request
    @token = replacement.fetch("access_token")
    rpc("tools/list")
    assert_response :success
    delete mcp_connection_path(@user.mcp_tokens.last.application_id)
    assert_redirected_to account_path(anchor: "mcp-connections")
    rpc("tools/list")
    assert_response :unauthorized
    post oauth_token_path, params: refresh.merge(refresh_token: replacement["refresh_token"])
    assert_response :bad_request
  end

  test "a read-only request cannot gain diagnostics from the approval form" do
    @authorization[:scope] = MCPClient::READ
    tokens = connect(diagnostics: true)
    assert_equal MCPClient::READ, tokens.fetch("scope")
  end

  test "a read-only registration cannot request diagnostics or use a different callback path" do
    post oauth_register_path, params: { client_name: "Example", redirect_uris: [ @authorization[:redirect_uri] ] }, as: :json
    assert_response :created
    @authorization[:client_id] = response.parsed_body.fetch("client_id")
    sign_in_as @user
    get oauth_authorize_path, params: @authorization
    assert_response :bad_request
    @authorization[:scope] = MCPClient::READ
    get oauth_authorize_path, params: @authorization.merge(redirect_uri: "http://127.0.0.1:51704/other")
    assert_response :bad_request
    post oauth_token_path, params: exchange_request(diagnostics: true)
    assert_response :success
    assert_equal MCPClient::READ, response.parsed_body.fetch("scope")
  end

  test "discovery rechecks access to the producer on each call" do
    producer = repositories(:one)
    create(:library, repository: producer)
    stub_github_access(@user, repositories: [ producer ])
    connect
    assert_not_called(FindingCatalog, :new) { tool("list_consumers", producer: producer.full_name) }
    assert_equal false, data.fetch("tests_run")

    stub_github_access(@user, repositories: [])
    tool("list_consumers", producer: producer.full_name)
    assert result.fetch("isError")
    assert_equal I18n.t!("mcp.errors.unavailable"), result.fetch("content").sole.fetch("text")
  end

  test "discovery rechecks public enrollment visibility before the webhook arrives" do
    producer = repositories(:one)
    library = create(:library, repository: producer)
    app = create(:repository)
    enrollment = create(:enrollment, producer:, app:)
    consumer = create(:consumer, :enabled, library:, repository: app, enrollment:)
    stub_github_access(@user, repositories: [ producer ])
    stub_public_repository(app)
    connect

    with_memory_cache do
      tool("list_consumers", producer: producer.full_name)
      assert_equal consumer.command_arguments, data.fetch("results").sole.fetch("command")

      stub_request(:get, "https://api.github.com/repos/#{app.full_name}").to_return_json(body: {
        id: app.github_id, archived: false, visibility: "private", owner: { id: app.github_installation.account.github_id }
      })
      tool("list_consumers", producer: producer.full_name)
      assert_empty data.fetch("results")
      assert_not_includes response.body, app.full_name
      assert_not_includes response.body, "rspec"
    end
  end

  test "diagnostics require explicit consent, visible execution and matching run" do
    producer = repositories(:one)
    library = create(:library, repository: producer)
    run = create(:comparison, library:)
    consumer = create(:consumer, :enabled, library:)
    execution = create(:execution, consumer:, comparison: run, kind: "comparison", status: "regression", finished_at: Time.current,
      evidence: { base: [ { status: "pass" } ], candidate: [ { status: "fail", failure: "sensitive" * 400 } ], detail: "internal" })
    stub_github_access(@user, repositories: [ producer, consumer.repository ])
    connect(diagnostics: true)
    tool("list_consumers", producer: producer.full_name)
    assert_includes result.fetch("content").sole["text"], "No tests ran"
    assert_equal false, data["tests_run"]
    assert_equal consumer.repository.full_name, data["results"].sole["repository"]
    tool("investigate_pr", url: "https://example.org/pkg/pull/1")
    assert result["isError"]
    tool("investigate_pr", url: "https://github.com/#{producer.full_name}/pull/#{run.number}")
    assert_equal run.id, data["run"]
    assert_equal [ "fail" ], data["results"].sole["candidate"]
    assert_not_includes response.body, "sensitive"
    assert_not_includes response.body, "internal"
    tool("get_run", run: run.id)
    assert_not_includes response.body, "sensitive"
    tool("get_failure_details", run: run.id, execution: execution.id)
    assert_equal 2048, data["candidate"].length
    assert data["truncated"]
    assert_equal "internal", data["setup"]
    assert_not data.key?("base")
    assert_includes data.fetch("missing"), "configuration"
    assert_not_includes data.fetch("missing"), "candidate"
    other_run = create(:comparison, library:)
    tool("get_failure_details", run: other_run.id, execution: execution.id)
    assert result["isError"]
    assert_not_includes response.body, "sensitive"
    stub_github_access(@user, repositories: [ producer ])
    tool("get_failure_details", run: run.id, execution: execution.id)
    assert result["isError"]
    assert_not_includes response.body, "sensitive"
    run.supersede!
    tool("get_run", run: run.id)
    assert_equal "superseded", data["status"]
    assert_empty data["results"]
    tool("investigate_pr", producer: producer.full_name, number: run.number)
    assert result["isError"]
  end

  test "run and PR summary pages only check enrolled apps on the selected page" do
    producer = repositories(:one)
    library = create(:library, repository: producer)
    run = create(:comparison, library:)
    internal = create(:consumer, :enabled, library:)
    first = create(:execution, kind: "comparison", comparison: run, consumer: internal)
    public_apps = 20.times.map do
      app = create(:repository)
      enrollment = create(:enrollment, producer:, app:)
      consumer = create(:consumer, :enabled, library:, repository: app, enrollment:)
      execution = create(:execution, kind: "comparison", comparison: run, consumer:, advisory: true,
        status: "regression", finished_at: Time.current, reason: "test_failure",
        evidence: { inputs: { lockfile: consumer.lockfile }, base: [ { status: "pass" } ],
          candidate: [ { status: "fail", failure: "sensitive" * 400 }, { status: "fail" } ] })
      [ execution.id, stub_public_repository(app) ]
    end.sort_by(&:first)
    stub_public_repository(producer)
    stub_github_access(@user, repositories: [ producer, internal.repository ])
    connect

    assert_queries_match(/"executions"\.(?:\*|"evidence")/, count: 0) do
      tool("get_run", run: run.id, page: 2)
    end
    assert_includes result.fetch("content").sole.fetch("text"), "1 visible execution on page 2"
    assert_equal 21, data.fetch("total")
    assert_nil data.fetch("next_page")
    last = data.fetch("results").sole
    assert_equal public_apps.last.first, last["execution"]
    assert_equal %w[fail fail], last["candidate"]
    assert_equal "Gemfile.lock", last["lockfile"]
    assert_includes last["missing"], "restricted_diagnostics"
    assert_not last.key?("reason")
    assert_not_includes response.body, "sensitive"
    public_apps.first(19).each { |_, request| assert_not_requested request }
    assert_requested public_apps.last.last, times: 1

    tool("investigate_pr", producer: producer.full_name, number: run.number)
    assert_equal 2, data.fetch("next_page")
    assert_equal [ first.id, *public_apps.first(19).map(&:first) ], data.fetch("results").pluck("execution")
    public_apps.each { |_, request| assert_requested request, times: 1 }
  end

  test "advisory summaries require fresh visibility and respect app access on forks" do
    producer = repositories(:one)
    library = create(:library, repository: producer)
    run = create(:comparison, library:, fork: true)
    app = create(:repository)
    enrollment = create(:enrollment, producer:, app:)
    consumer = create(:consumer, :enabled, library:, repository: app, enrollment:)
    execution = create(:execution, kind: "comparison", comparison: run, consumer:, advisory: true,
      status: "incomplete", finished_at: Time.current, reason: "coverage_changed",
      evidence: { inputs: { lockfile: consumer.lockfile }, environment: { platform: "linux" } })
    stub_public_repository(producer)
    stub_public_repository(app)
    stub_github_access(@user, repositories: [ app ])
    connect

    with_memory_cache do
      tool("get_run", run: run.id)
      row = data.fetch("results").sole
      assert_equal "coverage_changed", row.fetch("reason")
      assert_not_includes row.fetch("missing"), "environment"
      assert_empty data.fetch("private_counts")

      stub_github_access(@user, repositories: [ producer ])
      consumer.disable!
      tool("get_run", run: run.id)
      row = data.fetch("results").sole
      assert_includes row.fetch("missing"), "configuration"
      assert_not row.key?("lockfile")
      assert_not row.key?("reason")

      stub_request(:get, "https://api.github.com/repos/#{app.full_name}").to_return(status: 404)
      tool("get_run", run: run.id)
      assert_empty data.fetch("results")
      assert_includes result.fetch("content").sole.fetch("text"), "0 visible executions"
      assert_not_includes response.body, execution.id
      assert_not_includes response.body, app.full_name

      stub_github_access(@user, repositories: [ app ])
      tool("get_run", run: run.id)
      assert result.fetch("isError")
      assert_not_includes response.body, run.id
    end
  end

  test "advisory diagnostics check only the requested app and producer and require current access" do
    producer = repositories(:one)
    library = create(:library, repository: producer)
    run = create(:comparison, library:, fork: true)
    app, other = create_list(:repository, 2)
    selected, unrelated = [ app, other ].map do |repo|
      enrollment = create(:enrollment, producer:, app: repo)
      consumer = create(:consumer, :enabled, library:, repository: repo, enrollment:)
      create(:execution, kind: "comparison", comparison: run, consumer:, advisory: true, status: "regression",
        finished_at: Time.current, evidence: { detail: repo.name })
    end
    stub_github_access(@user, repositories: [ app, other ])
    stub_public_repository(producer)
    stub_public_repository(app)
    unrelated_request = stub_public_repository(other)
    connect(diagnostics: true)

    tool("get_failure_details", run: run.id, execution: selected.id)
    assert_equal app.name, data.fetch("setup")
    assert_not_includes response.body, unrelated.id
    assert_not_requested unrelated_request

    stub_request(:get, "https://api.github.com/repos/#{app.full_name}").to_return(status: 404)
    tool("get_failure_details", run: run.id, execution: selected.id)
    assert result.fetch("isError")
    assert_not_includes response.body, app.name

    stub_github_access(@user, repositories: [ producer ])
    tool("get_failure_details", run: run.id, execution: unrelated.id)
    assert result.fetch("isError")
    assert_not_includes response.body, other.name
    assert_not_requested unrelated_request
  end

  test "overlapping logins keep their own callback while sharing one application per client" do
    sign_in_as @user
    local = "http://localhost:51704/callback"
    { @client.uid => @client.redirect_uri, register_client(local) => local }.each do |client_id, redirect_uri|
      @authorization.merge!(client_id:, redirect_uri:)
      first = exchange_request

      @authorization[:redirect_uri] = redirect_uri.sub(":51704/", ":54127/")
      second = exchange_request
      post oauth_token_path, params: first.merge(redirect_uri: second[:redirect_uri])
      assert_response :bad_request
      assert_equal "invalid_grant", response.parsed_body.fetch("error")

      assert_difference -> { @user.mcp_tokens.count }, 2 do
        [ second, first ].each do |exchange|
          post oauth_token_path, params: exchange
          assert_response :success
        end
      end
    end
  end

  test "registrations with the same name and callback have independent grants and revocation" do
    stub_github_access(@user, repositories: [])
    connect
    @authorization[:client_id] = register_client(@authorization[:redirect_uri])
    exchange = exchange_request
    post oauth_token_path, params: exchange.merge(client_id: @client.uid)
    assert_response :bad_request
    post oauth_token_path, params: exchange
    assert_response :success
    other_token = response.parsed_body.fetch("access_token")

    patch mcp_connection_path(@client), params: { mcp_connection: { name: "  Work MacBook  " } }
    assert_redirected_to account_path(anchor: "mcp-connections")
    rpc("tools/list")
    assert_response :success
    get account_path
    connections = @user.active_mcp_connections
    assert_equal 2, connections.size
    connections.each do |connection|
      client = connection.application
      label = I18n.t!("mcp.connection_label", name: client.name, id: client.uid.last(8))
      label = I18n.t!("mcp.named_connection", name: "Work MacBook", client: label) if client == @client
      assert_select "#mcp-connections .cluster:has(form[action=?])", mcp_connection_path(client) do
        assert_select "strong", text: label
        assert_select "form[data-turbo-confirm=?]", I18n.t!("accounts.connection.confirm", connection: label)
        assert_select "button[aria-label=?]", I18n.t!("accounts.connection.revoke_connection", connection: label)
      end
    end

    delete mcp_connection_path(@client)
    follow_redirect!
    assert_select "#mcp-connections strong", count: 1, text: /#{@authorization[:client_id].last(8)}/
    assert_select "#mcp-connections p", I18n.t!("accounts.connection.no_activity")
    assert_empty @user.mcp_connections
    rpc("tools/list")
    assert_response :unauthorized
    @token = other_token
    rpc("tools/list")
    assert_response :success
  end

  test "protocol and tool errors returned with HTTP 200 do not count as activity" do
    connect
    rpc("unknown/method")
    assert_response :ok
    assert_equal(-32601, response.parsed_body.dig("error", "code"))
    assert_nil @user.active_mcp_connections.sole.last_used_at

    rpc("tools/list")
    used_at = @user.active_mcp_connections.sole.last_used_at
    assert_not_nil used_at
    travel 2.minutes do
      tool("get_finding", id: "missing")
      assert result.fetch("isError")
      assert_equal used_at, @user.active_mcp_connections.sole.last_used_at
    end
  end

  test "last use follows successful MCP requests across refreshes without changing the name" do
    stub_github_access(@user, repositories: [])
    tokens = connect
    get mcp_path, headers: { "Authorization" => "Bearer #{@token}", "Accept" => "text/event-stream" }
    assert_response :method_not_allowed
    assert_nil @user.active_mcp_connections.sole.last_used_at

    used_at = Time.current.beginning_of_minute
    travel_to used_at do
      rpc("tools/list")
      assert_response :success
      patch mcp_connection_path(@client), params: { mcp_connection: { name: "Laptop" } }
      follow_redirect!
      assert_select "#mcp-connections time[data-local=time]", count: 2
      assert_select "#mcp-connections time[datetime=?]", used_at.utc.iso8601, text: I18n.l(used_at.utc, format: :connection)
      assert_select "#mcp-connections time[datetime=?]", @client.created_at.utc.iso8601
    end

    travel_to used_at + 5.minutes do
      post oauth_token_path, params: { grant_type: "refresh_token", refresh_token: tokens.fetch("refresh_token"),
        client_id: @client.uid, resource: MCPClient.resource }
      assert_response :success
      replacement = response.parsed_body.fetch("access_token")
      rpc("tools/list")
      assert_response :unauthorized
      assert_equal used_at, @user.active_mcp_connections.sole.last_used_at

      @token = replacement
      rpc("tools/list")
      assert_response :success
      connection = @user.active_mcp_connections.sole
      assert_equal "Laptop", connection.name
      assert_equal Time.current, connection.last_used_at
    end
  end

  test "names and activity are private to each account using the same client" do
    connect
    rpc("tools/list")
    path = mcp_connection_path(@client)
    patch path, params: { mcp_connection: { name: "Home" } }
    assert_response :see_other

    other = users(:two)
    sign_in_as other
    patch path, params: { mcp_connection: { name: "Other" } }
    assert_response :not_found
    connect(user: other)
    connection = other.active_mcp_connections.sole
    assert_nil connection.name
    assert_nil connection.last_used_at
    patch path, params: { mcp_connection: { name: "Other" } }
    assert_equal "Other", other.active_mcp_connections.sole.name
    assert_equal "Home", @user.active_mcp_connections.sole.name
    assert_equal "Example", @client.reload.name

    post oauth_revoke_path, params: { client_id: @client.uid, token: @token }
    assert_response :success
    assert_empty other.mcp_connections
    assert_equal "Home", @user.active_mcp_connections.sole.name
  end

  test "a rename rejects invalid names and stale approvals" do
    sign_in_as @user
    exchange_request
    path = mcp_connection_path(@client)
    patch path, params: { mcp_connection: { name: "Laptop" } }
    assert_response :see_other
    patch path, params: { mcp_connection: { name: [ "Laptop" ] } }, as: :json
    assert_response :bad_request
    { "a" * 81 => :too_long, "a\nb" => :invalid, "a\u202Eb" => :invalid }.each do |name, error|
      patch path, params: { mcp_connection: { name: } }
      assert_redirected_to account_path(anchor: "mcp-connections")
      assert_includes flash[:alert], I18n.t!("activerecord.errors.models.mcp_connection.attributes.name.#{error}", count: 80)
    end
    assert_equal "Laptop", @user.active_mcp_connections.sole.name
    travel 6.minutes do
      patch path, params: { mcp_connection: { name: "Too late" } }
      assert_response :not_found
    end
  end

  test "only the signed callback receives the decision and is allowed by the consent page" do
    sign_in_as @user
    redirect_uri = "http://localhost:52291/callback"
    @authorization.merge!(client_id: register_client(redirect_uri), redirect_uri:)
    proof = consent
    assert_includes response.headers.fetch("Content-Security-Policy").split("; "), "form-action 'self' http://localhost:52291/callback"
    post oauth_authorize_path, params: { mcp_consent: proof, decision: "deny", redirect_uri: "http://localhost:52292/callback" }
    assert_equal "access_denied", callback.fetch("error")
  end

  test "reject wrong resource, redirects, missing PKCE, invalid scopes and tampered consent" do
    sign_in_as @user
    [ { resource: "https://other.example" }, { redirect_uri: "http://localhost:9999/callback" }, { redirect_uri: nil },
      { code_challenge_method: "plain" }, { code_challenge: nil }, { code_challenge: "short" }, { response_mode: "form_post" },
      { scope: "write" }, { scope: MCPClient::DIAGNOSTICS }, { client_id: "unknown" }, { client_id: [ @client.uid ] } ].each do |overrides|
      get oauth_authorize_path, params: @authorization.merge(overrides)
      assert_response :bad_request
    end
    post oauth_authorize_path, params: { mcp_consent: "invalid", decision: "approve" }
    assert_response :bad_request
    proof = consent
    post oauth_authorize_path, params: { mcp_consent: proof, decision: [ "approve" ] }
    assert_response :bad_request
    post oauth_authorize_path, params: { mcp_consent: proof, decision: "deny" }
    assert_equal "access_denied", callback.fetch("error")
    assert_empty @user.mcp_grants
  end

  test "code requires its verifier and resource and cannot be reused" do
    sign_in_as @user
    request = exchange_request
    post oauth_token_path, params: request.merge(redirect_uri: "http://127.0.0.1:51704/other")
    assert_response :bad_request
    post oauth_token_path, params: request.merge(code_verifier: "x" * 64)
    assert_response :bad_request
    post oauth_token_path, params: request.merge(resource: "https://other.example")
    assert_response :bad_request
    post oauth_token_path, params: request
    assert_response :success
    post oauth_token_path, params: request
    assert_response :bad_request
  end

  test "access tokens expire and GitHub deauthorization removes consent" do
    connect
    rpc("tools/list")
    assert_predicate @user.mcp_connections, :any?
    travel 61.minutes do
      rpc("tools/list")
      assert_response :unauthorized
    end
    @user.revoke_github_authorization!
    assert_empty @user.mcp_grants
    assert_empty @user.mcp_tokens
    assert_empty @user.mcp_connections
    rpc("tools/list")
    assert_response :unauthorized
  end

  test "host, origin and request limits apply to public tools" do
    message = { jsonrpc: "2.0", method: "tools/list", id: 1 }
    headers = { "Accept" => "application/json, text/event-stream" }
    post mcp_public_path, params: message, headers: headers.merge("Origin" => "https://other.example"), as: :json
    assert_response :forbidden
    host! "other.example"
    rpc("tools/list")
    assert_response :forbidden
    host! PublicHosts::APP
    Rails.cache.stub(:increment, 121) do
      rpc("tools/list")
      assert_response :too_many_requests
    end
  end

  test "oversized MCP requests are rejected before Rails reads or parses JSON" do
    payload = { jsonrpc: "2.0", id: 1, method: "tools/list" }.to_json.ljust(64.kilobytes)
    headers = { "CONTENT_TYPE" => "application/json", "HTTP_ACCEPT" => "application/json, text/event-stream" }
    post mcp_public_path, params: payload, headers: headers
    assert_response :success
    assert_equal %w[search_findings get_finding], result.fetch("tools").pluck("name")

    [ mcp_path, mcp_public_path, oauth_register_path, "/mcp/public.json", "/mcp/" ].each do |path|
      post path, params: payload + " ", headers: headers
      assert_response 413
      assert_not request.env.key?("RAW_POST_DATA")
      assert_not request.env.key?("action_dispatch.request.request_parameters")
    end
  end

  test "an MCP body without a declared length is read only one byte beyond the limit" do
    env = Rack::MockRequest.env_for("https://#{PublicHosts::APP}/mcp/public", method: "POST",
      input: " " * 128.kilobytes, "CONTENT_TYPE" => "application/json", "HTTP_TRANSFER_ENCODING" => "chunked")
    env.delete("CONTENT_LENGTH")
    input = env.fetch("rack.input")
    assert_equal 413, Rails.application.call(env).first
    assert_equal 64.kilobytes + 1, input.pos
    assert_not env.key?("RAW_POST_DATA")
    assert_not env.key?("action_dispatch.request.request_parameters")
  end

  test "account removal destroys tokens and grants, including outstanding codes" do
    connect
    exchange_request
    @user.destroy!
    assert_empty Doorkeeper::AccessGrant.where(resource_owner_id: @user.id)
    assert_empty Doorkeeper::AccessToken.where(resource_owner_id: @user.id)
    rpc("tools/list")
    assert_response :unauthorized
  end

  test "expired consent and different browser sessions cannot authorize" do
    sign_in_as @user
    proof = consent
    travel 11.minutes do
      post oauth_authorize_path, params: { mcp_consent: proof, decision: "approve" }
      assert_response :bad_request
    end
    sign_in_as users(:two)
    post oauth_authorize_path, params: { mcp_consent: proof, decision: "approve" }
    assert_response :bad_request
  end

  test "account settings can revoke a pending approval before exchange" do
    stub_github_access(@user, repositories: [])
    sign_in_as @user
    exchange = exchange_request(diagnostics: true)
    path = mcp_connection_path(@user.mcp_grants.sole.application_id)
    get account_path
    assert_select "#mcp-connections form[action=?]", path
    assert_select "#mcp-connections span", I18n.t!("accounts.connection.details")
    delete path
    follow_redirect!
    assert_select "#mcp-connections form", count: 0
    post oauth_token_path, params: exchange
    assert_response :bad_request
  end

  test "pending grants share a client row with tokens and cease contributing permissions after expiration" do
    connect
    exchange_request(diagnostics: true)
    assert @user.active_mcp_connections.sole.diagnostics
    travel 6.minutes do
      assert_not @user.active_mcp_connections.sole.diagnostics
    end
  end

  test "client revocation and daily pruning preserve active sessions" do
    unused = register_client(@authorization[:redirect_uri])
    tokens = connect
    rpc("tools/list")
    patch mcp_connection_path(@client), params: { mcp_connection: { name: "Work" } }
    post oauth_revoke_path, params: { client_id: unused, token: tokens.fetch("refresh_token"), token_type_hint: "refresh_token" }
    assert_response :forbidden
    assert_equal "Work", @user.active_mcp_connections.sole.name

    post oauth_revoke_path, params: { client_id: @client.uid, token: tokens["refresh_token"], token_type_hint: "refresh_token" }
    assert_response :success
    assert_empty @user.mcp_connections
    rpc("tools/list")
    assert_response :unauthorized
    connect
    connection = @user.active_mcp_connections.sole
    assert_nil connection.last_used_at
    assert_nil connection.name
    rpc("tools/list")
    travel 2.days do
      MCPClient.prune
      assert_not Doorkeeper::Application.exists?(uid: unused)
      assert Doorkeeper::Application.exists?(uid: @client.uid)
      assert_empty @user.mcp_grants
      assert_equal 1, @user.mcp_tokens.count
      assert_not_nil @user.active_mcp_connections.sole.last_used_at
    end
  end

  test "client revocation preserves other sessions and pending approvals for the same registration" do
    first = connect
    patch mcp_connection_path(@client), params: { mcp_connection: { name: "Work" } }
    post oauth_token_path, params: exchange_request
    assert_response :success
    second = response.parsed_body

    post oauth_revoke_path, params: { client_id: @client.uid, token: first.fetch("access_token") }
    assert_response :success
    assert_equal "Work", @user.active_mcp_connections.sole.name
    exchange_request
    post oauth_revoke_path, params: { client_id: @client.uid, token: second.fetch("refresh_token"), token_type_hint: "refresh_token" }
    assert_response :success
    MCPClient.prune
    assert_equal "Work", @user.active_mcp_connections.sole.name
    travel 6.minutes do
      connect
      assert_nil @user.active_mcp_connections.sole.name
    end
  end

  test "pruning expired approvals removes only the inactive account's metadata on a shared registration" do
    sign_in_as @user
    exchange_request
    patch mcp_connection_path(@client), params: { mcp_connection: { name: "Expired" } }
    assert_equal "Expired", @user.mcp_connections.sole.name

    other = users(:two)
    connect(user: other)
    patch mcp_connection_path(@client), params: { mcp_connection: { name: "Active" } }
    travel 6.minutes do
      MCPClient.prune
      assert_empty @user.mcp_connections
      assert_equal "Active", other.mcp_connections.sole.name
    end
  end

  test "a private opted-in app is counted without exposing execution details, including on forks" do
    producer = repositories(:one)
    library = create(:library, repository: producer)
    run = create(:comparison, library:, fork: true)
    app = create(:repository, private: true)
    enrollment = create(:enrollment, producer:, app:)
    consumer = create(:consumer, :enabled, library:, repository: app, enrollment:)
    execution = create(:execution, kind: "comparison", comparison: run, consumer:, advisory: true, status: "regression",
      finished_at: Time.current, evidence: { detail: "private failure" })
    stub_github_access(@user, repositories: [ producer ])
    stub_public_repository(producer)
    connect(diagnostics: true)
    tool("get_run", run: run.id)
    assert_equal({ "regression" => 1 }, data["private_counts"])
    assert_empty data["results"]
    assert_not data.key?("conclusion")
    assert_includes result.fetch("content").sole.fetch("text"), "1 private app · New regression"
    assert_includes result.fetch("content").sole.fetch("text"), "0 visible executions"
    tool("investigate_pr", producer: producer.full_name, number: run.number)
    assert_includes result.fetch("content").sole.fetch("text"), "1 private app · New regression"
    [ execution.id, app.full_name, "private failure" ].each { |secret| assert_not_includes response.body, secret }
    tool("get_failure_details", run: run.id, execution: execution.id)
    assert result["isError"]
    assert_not_includes response.body, "private failure"
  end

  private

  def register_client(redirect_uri)
    post oauth_register_path, params: { client_name: @client.name, redirect_uris: [ redirect_uri ], scope: MCPClient::SCOPES.join(" ") }, as: :json
    assert_response :created
    response.parsed_body.fetch("client_id")
  end

  def stub_public_repository(repository)
    stub_github_installation_token(repository.github_installation)
    stub_request(:get, "https://api.github.com/repos/#{repository.full_name}").to_return_json(body: {
      id: repository.github_id, archived: false, visibility: "public", owner: { id: repository.github_installation.account.github_id }
    })
  end

  def connect(user: @user, diagnostics: false)
    sign_in_as user
    post oauth_token_path, params: exchange_request(diagnostics:)
    assert_response :success
    tokens = response.parsed_body
    @token = tokens.fetch("access_token")
    stored = user.mcp_tokens.where(revoked_at: nil).sole
    assert_not_equal @token, stored.token
    assert_not_equal tokens.fetch("refresh_token"), stored.refresh_token
    tokens
  end

  def consent
    get oauth_authorize_path, params: @authorization
    assert_response :success
    assert_equal "no-store", response.headers["Cache-Control"]
    assert_select ".site-header", count: 0
    assert_select ".site-footer", count: 0
    assert_select "a.auth-shell__home[href=?]", libraries_path
    assert_select "section.auth-card"
    if @authorization[:scope].include?(MCPClient::DIAGNOSTICS)
      assert_select "input[name=diagnostics][type=checkbox]:not([checked])"
    else
      assert_select "input[name=diagnostics]", count: 0
    end
    css_select("input[name=mcp_consent]").sole["value"]
  end

  def exchange_request(diagnostics: false)
    proof = consent
    post oauth_authorize_path, params: { mcp_consent: proof, decision: "approve", diagnostics: diagnostics ? "1" : "0" }
    redirect = callback
    assert_equal "example", redirect.fetch("state")
    assert_equal Rails.configuration.x.compatibility_origin, redirect.fetch("iss")
    @authorization.slice(:resource, :client_id, :redirect_uri).merge(grant_type: "authorization_code", code: redirect.fetch("code"), code_verifier: @verifier)
  end

  def callback
    assert_response :see_other
    assert_equal @authorization[:redirect_uri], response.location.split("?").first
    URI.decode_www_form(URI(response.location).query).to_h
  end

  def modern_rpc(method)
    version = "2026-07-28"
    headers = { "Accept" => "application/json, text/event-stream", "MCP-Protocol-Version" => version, "MCP-Method" => method }
    meta = { "io.modelcontextprotocol/protocolVersion" => version, "io.modelcontextprotocol/clientCapabilities" => {} }
    post mcp_public_path, params: { jsonrpc: "2.0", id: 1, method:, params: { _meta: meta } }, headers:, as: :json
  end

  def rpc(method, **params)
    headers = { "Accept" => "application/json, text/event-stream" }
    headers["Authorization"] = "Bearer #{@token}" if @token
    post @token ? mcp_path : mcp_public_path, params: { jsonrpc: "2.0", id: 1, method:, params: }, headers:, as: :json
  end

  def tool(name, **arguments)
    rpc("tools/call", name:, arguments:)
    assert_response :success
    assert_equal "no-store", response.headers["Cache-Control"]
  end

  def result
    response.parsed_body.fetch("result") { flunk response.parsed_body["error"].inspect }
  end

  def data
    result.fetch("structuredContent")
  end
end
