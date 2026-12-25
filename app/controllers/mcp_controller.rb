class MCPController < ActionController::API
  wrap_parameters false
  before_action :no_store
  rate_limit to: 120, within: 1.minute

  def catalog
    serve(MCPServer.new)
  end

  def connected
    token = Doorkeeper::OAuth::Token.authenticate(request, :from_bearer_authorization)
    unless token&.accessible? && token.resource == MCPClient.resource && token.scopes.include?(MCPClient::READ)
      response.headers["WWW-Authenticate"] = %(Bearer resource_metadata="#{Rails.configuration.x.compatibility_origin}/.well-known/oauth-protected-resource/mcp")
      Appsignal.increment_counter("mcp.unauthorized")
      return head :unauthorized
    end

    user = User.find(token.resource_owner_id)
    server = MCPServer.new(user:, diagnostics: token.scopes.include?(MCPClient::DIAGNOSTICS))
    serve(server) { user.record_mcp_use!(token) }
  end

  private

  def serve(server, &on_success)
    request.env["rack.input"]&.rewind
    self.status, headers, self.response_body = server.call(request.env, &on_success)
    response.headers.merge!(headers)
  end
end
