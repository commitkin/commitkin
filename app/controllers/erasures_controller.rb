class ErasuresController < ApplicationController
  allow_unauthenticated_access only: :show
  rescue_from ActiveSupport::MessageVerifier::InvalidSignature, with: -> { head :not_found }

  def show
    @erasure = Erasure.find_signed!(params[:id], purpose: :erasure_receipt)
    response.headers["Referrer-Policy"] = "no-referrer"
    response.headers["Cache-Control"] = "no-store"
  end

  def create
    return redirect_to_sign_in unless Current.user

    scope = params.expect(:scope)
    receipt = case scope
    when "personal"
      Current.session.erase_personal_account!(params[:target])
    when "organization"
      installation = GitHubInstallation.eager_load(:account).find_signed!(params.expect(:target), purpose: :erase_installation)
      Current.session.erase_organization!(installation)
    else
      raise ActionController::BadRequest
    end
    return redirect_to account_path, alert: t(".changed"), status: :see_other unless receipt

    clear_browser_session if scope == "personal"
    redirect_to erasure_path(receipt.signed_id(purpose: :erasure_receipt)), status: :see_other
  rescue Session::Expired
    redirect_to_sign_in
  rescue Erasure::Pending
    redirect_to account_path, alert: t(".changed"), status: :see_other
  end

  private

  def redirect_to_sign_in
    clear_browser_session
    redirect_to new_session_path, status: :see_other
  end

  def clear_browser_session
    cookies.delete(authentication_cookie_name)
    reset_session
    Current.session = nil
  end
end
