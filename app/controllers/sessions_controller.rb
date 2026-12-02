class SessionsController < ApplicationController
  allow_unauthenticated_access only: %i[ new developer create failure ]
  rate_limit to: 10, within: 3.minutes, only: :create, with: -> { redirect_to new_session_path, alert: t(".rate_limited") }

  def new
    redirect_to libraries_path if authenticated?
  end

  def create
    auth_hash = request.env["omniauth.auth"]
    unless auth_hash
      redirect_to new_session_path, alert: t(".missing_auth")
      return
    end

    if Rails.env.development? && auth_hash.provider == "developer"
      # OmniAuth restores these params from the CSRF-checked sign-in POST.
      user = User.from_developer_login(auth_hash.uid) if request.env["omniauth.params"]["login"] == auth_hash.uid
      return redirect_to new_session_path, alert: t(".demo_unavailable") unless user
    else
      user = User.from_omniauth!(auth_hash)
    end

    start_new_session_for user
    redirect_to after_authentication_url
  end

  def destroy
    terminate_session
    redirect_to new_session_path, status: :see_other
  end

  def failure
    redirect_to new_session_path, alert: t(".default")
  end
end
