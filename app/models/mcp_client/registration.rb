class MCPClient::Registration
  GRANTS = %w[authorization_code refresh_token].freeze

  def initialize(metadata)
    @metadata = metadata
    @name = metadata["client_name"]
    @redirects = metadata["redirect_uris"]
    scope = metadata.fetch("scope", MCPClient::READ)
    @scopes = scope.split.uniq if scope.is_a?(String)
  end

  def register
    return { error: "invalid_redirect_uri" } unless valid_redirects?
    return { error: "invalid_client_metadata" } unless valid_metadata?

    client = Doorkeeper::Application.create!(name: @name.strip, redirect_uri: @redirects, confidential: false, scopes: @scopes.join(" "))
    { client_id: client.uid, client_id_issued_at: client.created_at.to_i, client_name: client.name,
      redirect_uris: @redirects, token_endpoint_auth_method: "none", grant_types: GRANTS,
      response_types: %w[code], scope: client.scopes.to_s }
  end

  private

  def valid_redirects?
    @redirects.is_a?(Array) && @redirects.size.between?(1, 8) && @redirects.all? { |uri| MCPClient.callback(uri) }
  end

  def valid_metadata?
    return false unless @name.is_a?(String) && @name.present? && @name.length <= 100 && !@name.match?(/[\p{Cc}\p{Cf}]/)
    return false unless @scopes && @scopes.include?(MCPClient::READ) && (@scopes - MCPClient::SCOPES).empty?
    return false unless @metadata.fetch("token_endpoint_auth_method", "none") == "none"
    return false unless @metadata.fetch("response_types", %w[code]) == %w[code]

    grants = @metadata.fetch("grant_types", GRANTS)
    grants.is_a?(Array) && grants.include?("authorization_code") && (grants - GRANTS).empty?
  end
end
