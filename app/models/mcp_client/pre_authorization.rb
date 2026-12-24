class MCPClient::PreAuthorization < Doorkeeper::OAuth::PreAuthorization
  # Doorkeeper stores validations on the declaring class, not its subclasses.
  singleton_class.delegate :validations, to: :superclass

  def valid_for_consent?
    custom_access_token_attributes[:resource] == MCPClient.resource &&
      /\A[A-Za-z0-9_-]{43}\z/.match?(code_challenge) &&
      authorizable? && scopes.include?(MCPClient::READ)
  end

  private

  def validate_redirect_uri
    MCPClient.valid_redirect?(client.redirect_uri, redirect_uri)
  end
end
