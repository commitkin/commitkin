class CLISessionsController < ActionController::API
  include ActionController::HttpAuthentication::Token::ControllerMethods

  before_action :no_store

  def show
    user = authenticate_with_http_token { |token, _options| CLISession.for_token(token)&.user }
    return head :unauthorized unless user

    unless user.cli_access_available?
      return render json: { error: "github_authorization_expired" }, status: :forbidden
    end

    render json: { login: user.login }
  end

  def destroy
    device = authenticate_with_http_token { |token, _options| CLISession.for_token(token) }
    return head :unauthorized unless device

    device.destroy!
    head :no_content
  end
end
