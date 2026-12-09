module AnalyticsPreferences
  extend ActiveSupport::Concern

  included do
    helper_method :analytics_preference
  end

  private

  def analytics_cookie_name
    Rails.application.config.x.analytics_cookie_name
  end

  # The current consent ID, or "declined", followed by the previous ID kept after sign-out.
  def analytics_cookie
    Array(cookies.signed[analytics_cookie_name])
  end

  def analytics_consent
    return unless Rails.configuration.x.analytics_enabled
    value, = analytics_cookie
    return if value.blank? || value == "declined"

    AnalyticsConsent.active.find_by(id: value)
  end

  def analytics_preference
    return @analytics_preference if defined?(@analytics_preference)

    @analytics_preference = if analytics_consent
      :allowed
    elsif analytics_cookie.any?
      :declined
    end
  end

  def remember_analytics(value, previous: nil)
    cookies.signed[analytics_cookie_name] = { value: [ value, previous ].compact, domain: %w[.commitkin.com], httponly: true,
      same_site: :lax, expires: 1.year.from_now }
  end

  def identify_analytics(user, consent = analytics_consent)
    return unless consent

    consent.identify!(user).tap { remember_analytics(it.id) }
  end
end
