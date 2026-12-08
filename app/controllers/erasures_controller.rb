class ErasuresController < ApplicationController
  allow_unauthenticated_access only: :show
  rescue_from ActiveSupport::MessageVerifier::InvalidSignature, with: -> { head :not_found }

  def show
    @erasure = Erasure.find_signed!(params[:id], purpose: :erasure_receipt)
    response.headers["Referrer-Policy"] = "no-referrer"
    response.headers["Cache-Control"] = "no-store"
  end

  def create
    user = Current.user or return redirect_to_sign_in
    scope = params.expect(:scope)
    owners = [ user.github_id ]
    if scope == "organization"
      installation = GitHubInstallation.eager_load(:account).find_signed!(params.expect(:target), purpose: :erase_installation)
      organization_id = installation.account.github_id
      owners << organization_id
    end

    receipt = Erasure.with_owner(*owners) do
      session = user.sessions.lock.find_by(id: Current.session.id) or return redirect_to_sign_in
      raise User::Access::Denied unless session.verified_for_erasure?

      case scope
      when "personal"
        target = GitHubInstallation.find_signed!(params[:target], purpose: :erase_installation) if params[:target].present?
        Erasure.for_person(user, target:)
      when "organization"
        installation.reload
        raise Erasure::Pending unless installation.account.github_id == organization_id
        raise User::Access::Denied unless installation.account.organization? && access.organization_owner?(installation, fresh: true)
        session.update!(erasure_verified_at: nil)
        Erasure.remove!(owner_id: installation.account.github_id, installation_number: installation.github_id)
      else
        raise ActionController::BadRequest
      end
    end
    return redirect_to account_path, alert: t(".changed"), status: :see_other unless receipt

    clear_browser_session if scope == "personal"
    redirect_to erasure_path(receipt.signed_id(purpose: :erasure_receipt)), status: :see_other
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
