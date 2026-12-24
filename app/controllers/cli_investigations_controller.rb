class CLIInvestigationsController < ActionController::API
  include CLIAuthentication

  rescue_from(ActiveRecord::SoleRecordExceeded) { head :conflict }

  def show
    visible = @cli_session.user.access(fresh: true).repositories
    selector = if params[:run]
      { run: params.expect(:run) }
    else
      revision = params[:number] ? { number: params.expect(:number) } : { head_sha: params.expect(:head) }
      { producer: params.expect(:producer), **revision }
    end

    render json: Comparison::Investigation.lookup(visible, **selector).document
  end
end
