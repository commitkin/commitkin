class CLILoginsController < ApplicationController
  layout "auth"

  before_action :no_store
  before_action :require_github_access, except: :destroy
  rate_limit to: 10, within: 10.minutes, only: :review, name: "account", by: -> { Current.user.id }
  rate_limit to: 30, within: 10.minutes, only: :review, name: "ip"

  def new
  end

  def review
    @authorization = CLIDeviceAuthorization.lookup(params.expect(:user_code))
    return invalid_code unless @authorization

    @approval = @authorization.signed_id(purpose: approval_purpose, expires_at: @authorization.expires_at)
  end

  def create
    proof, decision = params.expect(:cli_approval, :decision)
    return invalid_code unless proof.is_a?(String)

    return head :bad_request unless %w[approve deny].include?(decision)

    authorization = CLIDeviceAuthorization.find_signed(proof, purpose: approval_purpose)
    @approved = decision == "approve"
    invalid_code unless authorization&.decide(Current.session, approve: @approved)
  end

  def destroy
    Current.user.revoke_cli_device!(params.expect(:id))
    redirect_to cli_path(anchor: "cli-devices"), status: :see_other, notice: t(".revoked")
  end

  private

  def require_github_access
    return if Current.user.github_access_available?

    terminate_session
    session[:return_to_after_authenticating] = cli_login_url
    redirect_to new_session_path, alert: t("cli_logins.expired"), status: :see_other
  end

  def approval_purpose
    "cli_approval/#{Current.session.id}"
  end

  def invalid_code
    flash.now[:alert] = t("cli_logins.invalid")
    render :new, status: :unprocessable_content
  end
end
