class AnalyticsRegistration < ApplicationRecord
  belongs_to :library
  belongs_to :analytics_consent
  after_create -> { analytics_consent.record!("package_registered") }
end

# == Schema Information
#
# Table name: analytics_registrations
# Database name: primary
#
#  id                   :uuid             not null, primary key
#  analytics_consent_id :uuid             not null
#  library_id           :uuid             not null
#
# Indexes
#
#  index_analytics_registrations_on_analytics_consent_id  (analytics_consent_id)
#  index_analytics_registrations_on_library_id            (library_id) UNIQUE
#
# Foreign Keys
#
#  fk_rails_...  (analytics_consent_id => analytics_consents.id) ON DELETE => cascade
#  fk_rails_...  (library_id => libraries.id) ON DELETE => cascade
#
