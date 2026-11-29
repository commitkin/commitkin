module GitHubAccess
  extend ActiveSupport::Concern

  included do
    rescue_from User::Access::Denied, with: :deny_access
    rescue_from User::Access::Expired, with: :reauthenticate
  end

  private

  def access
    Current.user.access
  end

  def visible_repositories
    access.repositories
  end

  # A visible record the user may not change. Invisible records are scoped out and return 404.
  def deny_access
    redirect_back_or_to installations_path, alert: t("access.denied"), status: :see_other
  end

  def reauthenticate
    terminate_session
    request_authentication
  end
end
