module AnalyticsPreferences
  extend ActiveSupport::Concern

  included do
    before_action :retire_legacy_analytics_cookie
    after_action :sync_web_analytics_pause
    helper_method :count_analytics?, :analytics_opt_out_cookie_name, :analytics_pause_cookie_name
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

  def analytics_opt_out_cookie_name
    "#{analytics_cookie_name}_off"
  end

  def analytics_pause_cookie_name
    "#{analytics_cookie_name}_paused"
  end

  # Only the app can see the session cookie. Share a suppression flag, never the session.
  def sync_web_analytics_pause
    return unless request.host.downcase == PublicHosts::APP && Rails.configuration.x.posthog_project_token.present?

    if cookies[authentication_cookie_name].present?
      unless cookies[analytics_pause_cookie_name]
        cookies.permanent[analytics_pause_cookie_name] = { value: "1", domain: ".commitkin.com", same_site: :lax, secure: true }
      end
    elsif cookies[analytics_pause_cookie_name]
      cookies.delete(analytics_pause_cookie_name, domain: ".commitkin.com")
    end
  end

  def count_analytics?
    Rails.configuration.x.analytics_enabled && cookies.signed[analytics_cookie_name] != "declined"
  end

  def retire_legacy_analytics_cookie
    value = cookies.signed[analytics_cookie_name]
    remember_analytics_choice(value.first == "declined") if value.is_a?(Array)
  end

  def remember_analytics_choice(declined)
    # An open tab or restored snapshot must see a decline without reading the signed HttpOnly cookie.
    if declined
      options = { domain: %w[.commitkin.com], same_site: :lax, expires: 1.year.from_now }
      cookies.signed[analytics_cookie_name] = options.merge(value: "declined", httponly: true)
      cookies[analytics_opt_out_cookie_name] = options.merge(value: "1")
    else
      cookies.delete(analytics_cookie_name, domain: %w[.commitkin.com])
      cookies.delete(analytics_opt_out_cookie_name, domain: %w[.commitkin.com])
    end
  end
end
