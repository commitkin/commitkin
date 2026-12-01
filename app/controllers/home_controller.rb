class HomeController < ApplicationController
  allow_unauthenticated_access
  layout "marketing"

  def show
    return if request.host == PublicHosts::MARKETING

    if authenticated?
      redirect_to libraries_path
    elsif request.host == PublicHosts::APP
      redirect_to new_session_path
    end
  end
end
