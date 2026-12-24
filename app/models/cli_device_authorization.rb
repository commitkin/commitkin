class CLIDeviceAuthorization < ApplicationRecord
  LIFETIME = 10.minutes
  INTERVAL = 5
  ALPHABET = "BCDFGHJKLMNPQRSTVWXZ".chars.freeze

  belongs_to :user, optional: true
  validates :device_name, format: { with: /\A[[:alnum:]][[:alnum:] ._()-]{0,79}\z/ }

  scope :unexpired, -> { where.not(expires_at: ..Time.current) }
  scope :undecided, -> { where(user_id: nil, denied_at: nil) }

  def self.prune
    where(expires_at: ..Time.current).in_batches.delete_all
  end

  def self.start!(device_name:)
    device_code = SecureRandom.hex(32)
    user_code = SecureRandom.alphanumeric(8, chars: ALPHABET)
    create!(device_name:, expires_at: LIFETIME.from_now, device_code_digest: Digest::SHA256.hexdigest(device_code),
      user_code_digest: user_code_digest(user_code))
    { device_code:, user_code: "#{user_code.first(4)}-#{user_code.last(4)}", expires_in: LIFETIME.to_i, interval: INTERVAL }
  end

  def self.lookup(code)
    return unless code.is_a?(String) && code.bytesize <= 12

    undecided.unexpired.find_by(user_code_digest: user_code_digest(code.delete(" -").upcase))
  end

  def self.user_code_digest(code)
    OpenSSL::HMAC.hexdigest("SHA256", Rails.application.key_generator.generate_key("cli user code"), code)
  end
  private_class_method :user_code_digest

  def decide(session, approve:)
    user = session.user
    user.with_lock do
      return false unless user.sessions.exists?(session.id)

      pending = self.class.undecided.lock.find_by(id:)
      return false unless pending && pending.expires_at.future?

      pending.update!(approve ? { user: } : { denied_at: Time.current })
    end
  end

  def self.redeem(device_code)
    request = find_by(device_code_digest: Digest::SHA256.hexdigest(device_code))
    return { error: "expired_token" } unless request && request.expires_at.future?
    return { error: "access_denied" } if request.denied_at?
    return { error: "authorization_pending" } unless request.user_id

    # Lock the user first, just as we do when revoking all GitHub access.
    transaction do
      user = User.lock.find_by(id: request.user_id)
      approval = user.cli_device_authorizations.lock.find_by(id: request.id) if user
      return { error: "expired_token" } unless approval && approval.expires_at.future?

      token = user.cli_sessions.create_with(id: approval.id).issue!(device_name: approval.device_name)
      approval.destroy!
      { access_token: token, token_type: "Bearer", login: user.login }
    end
  end
end

# == Schema Information
#
# Table name: cli_device_authorizations
# Database name: primary
#
#  id                 :uuid             not null, primary key
#  denied_at          :datetime
#  device_code_digest :string           not null
#  device_name        :string           not null
#  expires_at         :datetime         not null
#  user_code_digest   :string           not null
#  created_at         :datetime         not null
#  updated_at         :datetime         not null
#  user_id            :uuid
#
# Indexes
#
#  index_cli_device_authorizations_on_device_code_digest  (device_code_digest) UNIQUE
#  index_cli_device_authorizations_on_expires_at          (expires_at)
#  index_cli_device_authorizations_on_user_code_digest    (user_code_digest) UNIQUE
#  index_cli_device_authorizations_on_user_id             (user_id)
#
# Foreign Keys
#
#  fk_rails_...  (user_id => users.id) ON DELETE => cascade
#
