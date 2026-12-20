module AnalyticsPreferences
  extend ActiveSupport::Concern

  included do
    before_action :retire_legacy_analytics_cookie
    helper_method :count_analytics?
  end

  private

  def measure_page(page = nil)
    return unless count_analytics?

    Rails.error.handle do
      @referrer_category = params[:ref] == "github-outreach" ? "github-outreach" : AnalyticsCounter.referrer_category(request.referer)
      @acquisition_page = page
    end
  end

  def analytics_cookie_name
    Rails.configuration.x.analytics_cookie_name
  end

  def count_analytics?
    Rails.configuration.x.analytics_enabled && cookies.signed[analytics_cookie_name] != "declined"
  end

  def retire_legacy_analytics_cookie
    value = cookies.signed[analytics_cookie_name]
    remember_analytics_choice(value.first == "declined") if value.is_a?(Array)
  end

  def remember_analytics_choice(declined)
    if declined
      cookies.signed[analytics_cookie_name] = { value: "declined", domain: %w[.commitkin.com], httponly: true,
        same_site: :lax, expires: 1.year.from_now }
    else
      cookies.delete(analytics_cookie_name, domain: %w[.commitkin.com])
    end
  end
end
