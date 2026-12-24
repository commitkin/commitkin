class CLISessionsController < ActionController::API
  include CLIAuthentication

  def show
    user = @cli_session.user
    unless user.github_access_available?
      return render json: { error: "github_authorization_expired" }, status: :forbidden
    end

    render json: { login: user.login }
  end

  def destroy
    @cli_session.destroy!
    head :no_content
  end
end
