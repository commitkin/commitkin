class CLISession < ApplicationRecord
  belongs_to :user

  def self.for_token(token)
    return unless /\Acommitkin_cli_[0-9a-f]{64}\z/.match?(token)

    find_by(token_digest: Digest::SHA256.hexdigest(token))
  end

  def self.issue!(device_name:)
    token = "commitkin_cli_#{SecureRandom.hex(32)}"
    create!(device_name:, token_digest: Digest::SHA256.hexdigest(token))
    token
  end
end

# == Schema Information
#
# Table name: cli_sessions
# Database name: primary
#
#  id           :uuid             not null, primary key
#  device_name  :string           not null
#  token_digest :string           not null
#  created_at   :datetime         not null
#  updated_at   :datetime         not null
#  user_id      :uuid             not null
#
# Indexes
#
#  index_cli_sessions_on_token_digest  (token_digest) UNIQUE
#  index_cli_sessions_on_user_id       (user_id)
#
# Foreign Keys
#
#  fk_rails_...  (user_id => users.id) ON DELETE => cascade
#
