class AnalyticsEventsController < ApplicationController
  allow_unauthenticated_access
  rate_limit to: 120, within: 1.minute

  def create
    consent = analytics_consent or return head :no_content
    case params.expect(:event)
    when "homepage_viewed"
      category = params[:referrer_category]
      return head :bad_request unless AnalyticsEvent::REFERRERS.include?(category)
      consent.record!("homepage_viewed", referrer_category: category)
    when "connect_clicked"
      consent.record!("connect_clicked")
    else
      return head :bad_request
    end
    head :no_content
  end
end
