class HomeController < ApplicationController
  allow_unauthenticated_access
  layout "marketing"

  def show
    redirect_to installations_path if authenticated?
  end
end
