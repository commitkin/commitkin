module CLIAuthentication
  extend ActiveSupport::Concern

  included do
    include ActionController::HttpAuthentication::Token::ControllerMethods

    before_action :require_cli_session
    rescue_from(User::Access::Expired) { head :unauthorized }
  end

  private

  def require_cli_session
    no_store
    @cli_session = authenticate_with_http_token do |token, _options|
      CLISession.eager_load(:user).for_token(token)
    end
    head :unauthorized unless @cli_session
  end
end
