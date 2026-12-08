class Session < ApplicationRecord
  belongs_to :user

  def verified_for_erasure?
    erasure_verified_at && erasure_verified_at > 5.minutes.ago
  end
end

# == Schema Information
#
# Table name: sessions
# Database name: primary
#
#  id                  :uuid             not null, primary key
#  erasure_verified_at :datetime
#  ip_address          :string
#  user_agent          :string
#  created_at          :datetime         not null
#  updated_at          :datetime         not null
#  user_id             :uuid             not null
#
# Indexes
#
#  index_sessions_on_user_id  (user_id)
#
# Foreign Keys
#
#  fk_rails_...  (user_id => users.id) ON DELETE => cascade
#
