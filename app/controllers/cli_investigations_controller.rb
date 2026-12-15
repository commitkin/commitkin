class CLIInvestigationsController < ActionController::API
  include ActionController::HttpAuthentication::Token::ControllerMethods

  rescue_from(User::Access::Expired) { head :unauthorized }

  def show
    no_store
    user = authenticate_with_http_token do |token, _options|
      User.for_cli_token(token) if token.start_with?("commitkin_v2_")
    end
    return head :unauthorized unless user

    visible = User::Access.new(user, fresh: true).repositories
    scope = Comparison.visible_to(visible)
    if params[:run]
      comparison = scope.find(params.expect(:run))
    else
      producer = Repository.find_by_full_name(params.expect(:producer)) or return head :not_found
      matches = scope.where(library: producer.library).where.not(status: :superseded)
      matches = if params[:number]
        matches.where(number: params.expect(:number))
      else
        matches.where(head_sha: params.expect(:head))
      end
      runs = matches.limit(2).to_a
      return head :conflict if runs.many?
      comparison = runs.first or return head :not_found
    end

    render json: Comparison::Investigation.new(comparison, visible).document
  end
end
