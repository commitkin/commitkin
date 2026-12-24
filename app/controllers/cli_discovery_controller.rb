class CLIDiscoveryController < ActionController::API
  include ActionController::HttpAuthentication::Token::ControllerMethods

  rescue_from(User::Access::Expired) { head :unauthorized }

  def show
    no_store
    user = authenticate_with_http_token { |token, _options| CLISession.for_token(token)&.user }
    return head :unauthorized unless user

    visible = user.access.repositories
    producer = visible.find_by_full_name(params.expect(:producer)) or return head :not_found
    library = producer.library or return head :not_found

    consumer_name = params.expect(:consumer) if params[:consumer]
    include_gaps = params.expect(:include_gaps) if params[:include_gaps]
    render json: library.cli_discovery(visible, consumer_name:, include_gaps: include_gaps == "true")
  end
end
