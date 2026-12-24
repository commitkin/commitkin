class CLIInvestigationsController < ActionController::API
  include CLIAuthentication

  rescue_from(ActiveRecord::SoleRecordExceeded) { head :conflict }

  def show
    visible = User::Access.new(@cli_session.user, fresh: true).repositories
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
