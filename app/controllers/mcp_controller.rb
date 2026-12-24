class McpController < ActionController::API
  wrap_parameters false
  before_action :no_store
  rate_limit to: 120, within: 1.minute

  def catalog
    serve(McpServer.new)
  end

  def connected
    token = Doorkeeper::OAuth::Token.authenticate(request, :from_bearer_authorization)
    unless token&.accessible? && token.resource == McpClient.resource && token.scopes.include?(McpClient::READ)
      response.headers["WWW-Authenticate"] = %(Bearer resource_metadata="#{Rails.configuration.x.compatibility_origin}/.well-known/oauth-protected-resource/mcp")
      Appsignal.increment_counter("mcp.unauthorized")
      return head :unauthorized
    end

    user = User.find(token.resource_owner_id)
    serve(McpServer.new(user:, diagnostics: token.scopes.include?(McpClient::DIAGNOSTICS)))
  end

  private

  def serve(server)
    request.env["rack.input"]&.rewind
    self.status, headers, self.response_body = server.call(request.env)
    response.headers.merge!(headers)
  end
end
