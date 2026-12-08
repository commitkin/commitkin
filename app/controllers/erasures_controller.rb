class ErasuresController < ApplicationController
  allow_unauthenticated_access only: :show
  rescue_from ActiveSupport::MessageVerifier::InvalidSignature, with: -> { head :not_found }

  def show
    @erasure = Erasure.find_signed!(params[:id], purpose: :erasure_receipt)
    response.headers["Referrer-Policy"] = "no-referrer"
    response.headers["Cache-Control"] = "no-store"
  end

  def create
    user = Current.user
    receipt = Current.session.with_lock do
      raise User::Access::Denied unless Current.session.verified_for_erasure?

      case params.expect(:scope)
      when "personal"
        target = GitHubInstallation.find_signed!(params[:target], purpose: :erase_installation) if params[:target].present?
        Erasure.for_person(user, target:)
      when "organization"
        installation = GitHubInstallation.find_signed!(params.expect(:target), purpose: :erase_installation)
        raise User::Access::Denied unless installation.account.organization? && access.organization_owner?(installation, fresh: true)
        Current.session.update!(erasure_verified_at: nil)
        Erasure.remove!(owner_id: installation.account.github_id, installation_number: installation.github_id)
      else
        raise ActionController::BadRequest
      end
    end
    return redirect_to account_path, alert: t(".changed"), status: :see_other unless receipt

    if params[:scope] == "personal"
      cookies.delete(authentication_cookie_name)
      reset_session
      Current.session = nil
    end
    redirect_to erasure_path(receipt.signed_id(purpose: :erasure_receipt)), status: :see_other
  rescue Erasure::Pending
    redirect_to account_path, alert: t(".changed"), status: :see_other
  end
end
