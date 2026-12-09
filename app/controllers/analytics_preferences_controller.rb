class AnalyticsPreferencesController < ApplicationController
  allow_unauthenticated_access
  rate_limit to: 60, within: 1.minute

  def create
    return head :not_found unless Rails.configuration.x.analytics_enabled

    case params.expect(:choice)
    when "allow"
      consent = analytics_consent || AnalyticsConsent.create!
      if authenticated?
        identify_analytics(Current.user, consent)
      else
        remember_analytics(consent.id)
      end
      if params[:return_path] == root_path && AnalyticsEvent::REFERRERS.include?(params[:referrer_category])
        flash[:analytics_referrer] = params[:referrer_category]
      end
    when "decline"
      AnalyticsConsent.withdraw!(analytics_cookie, user: (Current.user if authenticated?))
      remember_analytics("declined")
    else
      return head :bad_request
    end
    destination = url_from(params[:return_path]) || privacy_path
    destination = privacy_path(anchor: "analytics") if destination == privacy_path
    redirect_to destination, status: :see_other
  end
end
