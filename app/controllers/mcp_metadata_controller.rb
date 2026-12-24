class McpMetadataController < ActionController::API
  def resource
    render json: { resource: McpClient.resource, authorization_servers: [ origin ],
      scopes_supported: McpClient::SCOPES, bearer_methods_supported: [ "header" ] }
  end

  def issuer
    render json: { issuer: origin, authorization_endpoint: "#{origin}/oauth/authorize", token_endpoint: "#{origin}/oauth/token",
      revocation_endpoint: "#{origin}/oauth/revoke", response_types_supported: [ "code" ],
      grant_types_supported: %w[authorization_code refresh_token], scopes_supported: McpClient::SCOPES,
      code_challenge_methods_supported: [ "S256" ], token_endpoint_auth_methods_supported: [ "none" ],
      authorization_response_iss_parameter_supported: true }
  end

  private

  def origin
    Rails.configuration.x.compatibility_origin
  end
end
