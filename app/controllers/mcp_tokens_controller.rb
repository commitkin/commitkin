class McpTokensController < Doorkeeper::TokensController
  before_action :no_store
  rate_limit to: 60, within: 1.minute

  def create
    return oauth_error("invalid_target") unless params[:resource] == McpClient.resource

    case params[:grant_type]
    when "authorization_code"
      return oauth_error("invalid_grant") unless McpClient.valid_redirect?(params[:client_id], params[:redirect_uri])

      credential = Doorkeeper::AccessGrant.by_token(params[:code]) if params[:code].is_a?(String)
      return oauth_error("invalid_grant") unless credential && credential.redirect_uri == params[:redirect_uri]
    when "refresh_token"
      credential = Doorkeeper::AccessToken.by_refresh_token(params[:refresh_token]) if params[:refresh_token].is_a?(String)
    else
      return oauth_error("unsupported_grant_type")
    end

    exchanged = McpClient.with_token_exchange(credential) { super }
    oauth_error("invalid_grant") unless exchanged
  end

  private

  def oauth_error(error)
    render json: { error: }, status: :bad_request
  end
end
