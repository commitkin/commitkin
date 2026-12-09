class AnalyticsEventsController < ApplicationController
  allow_unauthenticated_access
  rate_limit to: 120, within: 1.minute

  # The marketing page can submit same-origin JSON without starting a Rails session.
  skip_forgery_protection if: -> { request.media_type == "application/json" && request.origin == request.base_url }

  def create
    return head :no_content unless count_analytics?

    case params.expect(:event)
    when "homepage_viewed"
      category = params[:referrer_category]
      return head :bad_request unless AnalyticsCounter::REFERRERS.include?(category)
      AnalyticsCounter.record!("homepage_viewed", referrer_category: category)
    when "connect_clicked"
      AnalyticsCounter.record!("connect_clicked")
    else
      return head :bad_request
    end
    head :no_content
  end
end
