class AnalyticsConsent < ApplicationRecord
  belongs_to :user, optional: true
  has_many :events, class_name: "AnalyticsEvent", dependent: :delete_all
  scope :active, -> { where(revoked_at: nil) }

  def self.client
    PosthogClient.new(ingestion_host: ENV.fetch("POSTHOG_INGESTION_HOST"), project_token: Rails.configuration.x.posthog_project_token,
      api_host: ENV.fetch("POSTHOG_API_HOST"), project_id: ENV.fetch("POSTHOG_PROJECT_ID"), person_api_key: ENV["POSTHOG_PERSON_API_KEY"])
  end

  # Withdraws the given grants, every grant of the accounts they identify, and the user's grants.
  def self.withdraw!(ids, user: nil)
    grants = active.where(id: ids)
    user_ids = [ user&.id, *grants.where.not(user_id: nil).pluck(:user_id) ].compact
    grants.or(active.where(user_id: user_ids)).update_all(revoked_at: Time.current)
  end

  # Returns the consent that identifies the person, starting a fresh one when this consent
  # already belongs to another account.
  def identify!(person)
    return self if user_id == person.id
    return self.class.create!.identify!(person) if user_id?

    with_lock do
      next if revoked_at? || user_id == person.id
      raise ArgumentError, "Consent already belongs to another account" if user_id?

      update!(user: person)
      record!("$identify", "$anon_distinct_id" => id)
    end
    self
  end

  def record!(name, properties = {})
    events.create!(name:, properties:, distinct_id: user_id || id) unless revoked_at?
  end

  def activate!
    return if AnalyticsEvent.exists?(distinct_id: user_id, name: AnalyticsEvent::ACTIVATION)

    with_lock do
      return if revoked_at?

      AnalyticsEvent.create_or_find_by!(distinct_id: user_id, name: AnalyticsEvent::ACTIVATION) do |event|
        event.analytics_consent = self
      end
    end
  end

  def revoke!
    grants = user_id? ? self.class.where(user_id:) : self.class.where(id:)
    grants.active.update_all(revoked_at: Time.current)
  end
end

# == Schema Information
#
# Table name: analytics_consents
# Database name: primary
#
#  id         :uuid             not null, primary key
#  revoked_at :datetime
#  created_at :datetime         not null
#  updated_at :datetime         not null
#  user_id    :uuid
#
# Indexes
#
#  index_analytics_consents_on_user_id  (user_id)
#
# Foreign Keys
#
#  fk_rails_...  (user_id => users.id) ON DELETE => cascade
#
