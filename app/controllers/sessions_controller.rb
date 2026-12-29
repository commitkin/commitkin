class SessionsController < ApplicationController
  allow_unauthenticated_access only: %i[ new developer create failure ]
  rate_limit to: 10, within: 3.minutes, only: :create, with: -> { redirect_to new_session_path, alert: t(".rate_limited") }

  def new
    return redirect_to libraries_path if authenticated?

    measure_page
  end

  def create
    auth_hash = request.env["omniauth.auth"]
    unless auth_hash
      redirect_to new_session_path, alert: t(".missing_auth")
      return
    end

    started_at = request.env["omniauth.params"]&.fetch("started_at", nil)
    if (proof = request.env["omniauth.params"]&.fetch("erasure_session", nil))
      original = Session.find_signed(proof, purpose: :verify_erasure)
      unless auth_hash.provider == "github" && authenticated? && original == Current.session && auth_hash.uid.to_s == Current.user.github_id.to_s
        return redirect_to account_path, alert: t(".wrong_account"), status: :see_other
      end
      User.from_omniauth!(auth_hash, started_at:)
      original.update!(erasure_verified_at: Time.current)
      return redirect_to account_path, status: :see_other
    end

    if Rails.env.development? && auth_hash.provider == "developer"
      # OmniAuth restores these params from the CSRF-checked sign-in POST.
      user = User.from_developer_login(auth_hash.uid) if request.env["omniauth.params"]["login"] == auth_hash.uid
      return redirect_to new_session_path, alert: t(".demo_unavailable") unless user
    else
      user = User.from_omniauth!(auth_hash, started_at:)
    end

    destination = after_authentication_url
    terminate_session if authenticated?
    reset_session
    start_new_session_for user
    if count_analytics?
      AnalyticsCounter.measure do
        AnalyticsCounter.record!("signed_in")
        if auth_hash.provider == "github"
          AnalyticsCounter.record!(user.previously_new_record? ? "signed_up" : "returning_login")
        end
      end
    end
    redirect_to destination
  rescue Erasure::Pending
    redirect_to new_session_path, alert: t(".deletion_pending")
  end

  def destroy
    terminate_session
    redirect_to new_session_path, status: :see_other
  end

  def failure
    redirect_to new_session_path, alert: t(".default")
  end
end
