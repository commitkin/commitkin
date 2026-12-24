class McpAuthorizationsController < Doorkeeper::AuthorizationsController
  layout "application"
  before_action :no_store
  rate_limit to: 30, within: 1.minute
  content_security_policy only: :new do |policy|
    policy.form_action :self, -> { @callback }
  end

  def new
    return reauthenticate unless Current.user.github_access_available?

    @client = McpClient.registered(params.expect(:client_id))
    return head :bad_request unless @client && valid_request?

    @callback = pre_auth.redirect_uri
    @diagnostics = pre_auth.scopes.include?(McpClient::DIAGNOSTICS)
    @consent = verifier.generate(pre_auth_params.to_h, purpose: purpose, expires_in: 10.minutes)
  end

  def create
    proof, decision = params.expect(:mcp_consent, :decision)
    @approved = verifier.verified(proof, purpose: purpose) if proof.is_a?(String)
    return head :bad_request unless @approved && %w[approve deny].include?(decision)

    @approved = ActionController::Parameters.new(@approved).permit(*pre_auth_param_fields)
    @approved[:scope] = McpClient::READ unless params[:diagnostics] == "1"
    return head :bad_request unless valid_request?

    result = Current.user.with_mcp_authorization(Current.session) do
      decision == "approve" ? authorize_response : authorization.deny
    end
    return head :unauthorized unless result
    return head :bad_request unless result.redirectable?

    callback = URI(result.redirect_uri)
    callback.query = URI.encode_www_form(URI.decode_www_form(callback.query.to_s) + [ [ "iss", Rails.configuration.x.compatibility_origin ] ])
    redirect_to callback.to_s, allow_other_host: true, status: :see_other
  end

  private

  def pre_auth
    @pre_auth ||= McpClient::PreAuthorization.new(Doorkeeper.configuration, pre_auth_params, current_resource_owner)
  end

  def valid_request?
    request_params = pre_auth_params
    request_params.values.all?(String) && request_params[:resource] == McpClient.resource && request_params[:response_mode].nil? &&
      /\A[A-Za-z0-9_-]{43}\z/.match?(request_params[:code_challenge]) &&
      pre_auth.authorizable? && pre_auth.scopes.include?(McpClient::READ)
  end

  def pre_auth_params
    @approved || super
  end

  def verifier
    Rails.application.message_verifier(:mcp_consent)
  end

  def purpose
    "mcp/#{Current.session.id}"
  end
end
