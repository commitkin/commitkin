class AnalyticsEvent < ApplicationRecord
  REFERRERS = %w[github search direct other].freeze
  # Kept after delivery and withdrawal so each maintainer activates once.
  ACTIVATION = "first_downstream_check_completed"

  belongs_to :analytics_consent
  after_create_commit -> { AnalyticsDeliveryJob.perform_later(self) }

  def self.referrer_category(referer)
    return "direct" if referer.blank?

    case URI.parse(referer).host.to_s.downcase
    when /\A(?:.+\.)?github\.com\z/ then "github"
    when /\A(?:www\.)?(?:google\.[a-z.]+|bing\.com|duckduckgo\.com)\z/ then "search"
    else "other"
    end
  rescue URI::InvalidURIError
    "other"
  end

  def self.retry_pending
    where(delivered_at: nil, created_at: ...5.minutes.ago).find_each { AnalyticsDeliveryJob.perform_later(it) }
  end

  def self.prune
    where.not(name: ACTIVATION).where(delivered_at: ...1.day.ago).in_batches.delete_all
  end

  def deliver!
    analytics_consent.with_lock do
      reload
      return if delivered_at?
      if analytics_consent.revoked_at?
        destroy! unless name == ACTIVATION
      elsif Rails.configuration.x.posthog_project_token.present?
        AnalyticsConsent.client.capture(id:, name:, distinct_id:, properties:, timestamp: created_at)
      end
      update!(delivered_at: Time.current) unless destroyed?
    end
  end
end

# == Schema Information
#
# Table name: analytics_events
# Database name: primary
#
#  id                   :uuid             not null, primary key
#  delivered_at         :datetime
#  name                 :string           not null
#  properties           :jsonb            not null
#  created_at           :datetime         not null
#  analytics_consent_id :uuid             not null
#  distinct_id          :uuid             not null
#
# Indexes
#
#  index_analytics_events_on_analytics_consent_id  (analytics_consent_id)
#  index_analytics_events_on_created_at            (created_at) WHERE (delivered_at IS NULL)
#  one_activation_per_maintainer                   (distinct_id) UNIQUE WHERE ((name)::text = 'first_downstream_check_completed'::text)
#
# Foreign Keys
#
#  fk_rails_...  (analytics_consent_id => analytics_consents.id) ON DELETE => cascade
#
