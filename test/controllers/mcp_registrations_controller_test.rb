require "test_helper"

class MCPRegistrationsControllerTest < ActionDispatch::IntegrationTest
  setup do
    host! PublicHosts::APP
    https!
    @metadata = { client_name: "Example Agent", redirect_uris: [ "http://localhost:52001/callback" ],
      token_endpoint_auth_method: "none", grant_types: %w[authorization_code refresh_token], response_types: %w[code] }
  end

  test "each registration gets a distinct public client and defaults to read access" do
    ids = 2.times.map do
      post oauth_register_path, params: @metadata.merge(client_id: "supplied"), as: :json
      assert_response :created
      assert_equal "no-store", response.headers["Cache-Control"]
      registration = response.parsed_body
      assert_equal "none", registration.fetch("token_endpoint_auth_method")
      assert_equal @metadata[:redirect_uris], registration.fetch("redirect_uris")
      assert_equal MCPClient::READ, registration.fetch("scope")
      assert_not registration.key?("client_secret")
      assert_not_equal "supplied", registration.fetch("client_id")
      registration.fetch("client_id")
    end
    assert_not_equal(*ids)
    assert_empty Doorkeeper::AccessGrant.all
    assert_empty Doorkeeper::AccessToken.all
  end

  test "rejects registrations containing any unsupported or malformed redirect" do
    assert_no_difference "Doorkeeper::Application.count" do
      [ nil, [], "http://localhost:8080/callback", [ 1 ], [ "https://example.org/callback" ],
        [ "http://localhost:8080/callback", "http://localhost.example.org/callback" ],
        [ "http://[::1]:52001/callback" ], [ "http://localhost/callback", "http://[::1]/callback" ],
        [ "http://localhost:8080/callback\nhttp://example.org/callback" ], [ "http://localhost/../other" ],
        [ "http://localhost:123/callback?next=other" ], [ "http://127.0.0.1:99999/callback" ] ].each do |redirect_uris|
        post oauth_register_path, params: @metadata.merge(redirect_uris:), as: :json
        assert_response :bad_request
        assert_equal "invalid_redirect_uri", response.parsed_body.fetch("error")
      end
    end
  end

  test "only public authorization code clients with supported scopes can register" do
    assert_no_difference "Doorkeeper::Application.count" do
      [ { client_name: "" }, { client_name: [ "Example" ] }, { client_name: "Fake\nName" }, { client_name: "a" * 101 },
        { token_endpoint_auth_method: "client_secret_basic" }, { response_types: %w[token] }, { grant_types: %w[password] },
        { scope: "commitkin:write" }, { scope: MCPClient::DIAGNOSTICS }, { scope: [ MCPClient::READ ] } ].each do |overrides|
        post oauth_register_path, params: @metadata.merge(overrides), as: :json
        assert_response :bad_request
        assert_equal "invalid_client_metadata", response.parsed_body.fetch("error")
      end
    end
  end

  test "registration requires JSON and limits creation per IP" do
    post oauth_register_path, params: @metadata
    assert_response :unsupported_media_type
    Rails.cache.stub(:increment, 11) do
      post oauth_register_path, params: @metadata, as: :json
      assert_response :too_many_requests
    end
  end

  test "query parameters cannot supply or expand registration metadata" do
    post oauth_register_path(redirect_uris: @metadata[:redirect_uris]), params: @metadata.except(:redirect_uris), as: :json
    assert_response :bad_request
    assert_equal "invalid_redirect_uri", response.parsed_body.fetch("error")

    post oauth_register_path(scope: MCPClient::SCOPES.join(" ")), params: @metadata, as: :json
    assert_response :created
    assert_equal MCPClient::READ, response.parsed_body.fetch("scope")
  end
end
