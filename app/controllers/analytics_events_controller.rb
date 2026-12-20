class AnalyticsEventsController < ApplicationController
  allow_unauthenticated_access
  rate_limit to: 120, within: 1.minute

  # The marketing page can submit same-origin JSON without starting a Rails session.
  skip_forgery_protection if: -> { request.media_type == "application/json" && request.origin == request.base_url }

  def create
    return head :no_content unless count_analytics?

    event = params.expect(:event)
    category = params[:referrer_category]
    case event
    when *AnalyticsCounter::PAGE_EVENTS, "connect_clicked"
      # Older homepages submit Connect without a category.
      unless (event == "connect_clicked" && category.nil?) || AnalyticsCounter::REFERRERS.include?(category)
        return head :bad_request
      end
    when "install_clicked", "manage_access_clicked"
      return head :bad_request unless category.nil? && authenticated?
    else
      return head :bad_request
    end

    AnalyticsCounter.measure { AnalyticsCounter.record!(event, referrer_category: category || "") }
    head :no_content
  end
end
