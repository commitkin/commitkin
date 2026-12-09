class PendingFirstCheckCount < ApplicationRecord
  belongs_to :library
  after_create -> { AnalyticsCounter.record!("package_registered") }
end

# == Schema Information
#
# Table name: pending_first_check_counts
# Database name: primary
#
#  library_id :uuid             not null, primary key
#
# Foreign Keys
#
#  fk_rails_...  (library_id => libraries.id) ON DELETE => cascade
#
