class CLIInvestigationsController < ActionController::API
  include ActionController::HttpAuthentication::Token::ControllerMethods

  rescue_from(User::Access::Expired) { head :unauthorized }
  rescue_from(ActiveRecord::SoleRecordExceeded) { head :conflict }

  def show
    no_store
    user = authenticate_with_http_token { |token, _options| CLISession.for_token(token)&.user }
    return head :unauthorized unless user

    visible = User::Access.new(user, fresh: true).repositories
    comparisons = Comparison.visible_to(visible).preload(library: { repository: { github_installation: :account } })
    comparison = if params[:run]
      comparisons.find(params.expect(:run))
    else
      revision = params[:number] ? { number: params.expect(:number) } : { head_sha: params.expect(:head) }
      comparisons.current_for(params.expect(:producer)).find_sole_by(revision)
    end

    render json: Comparison::Investigation.new(comparison, visible).document
  end
end
