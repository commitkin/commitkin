class User < ApplicationRecord
  # GitHub assigns positive user IDs. Reserve a separate identity for local sign-in.
  DEMO_GITHUB_ID = -1

  encrypts :github_access_token
  encrypts :github_refresh_token

  def github_access_available?
    return true if demo?

    github_token_usable? && (!github_token_expires_at || github_token_expires_at.future?)
  end

  def cli_devices
    # Redemption replaces an approval with a session under the same ID. Read
    # approvals first so a poll between these queries cannot hide a device.
    approvals = cli_device_authorizations.unexpired.to_a
    (cli_sessions.to_a + approvals).uniq(&:id).sort_by(&:updated_at).reverse
  end

  def revoke_cli_device!(id)
    with_lock do
      device = cli_sessions.find_by(id:) || cli_device_authorizations.find(id)
      device.destroy!
    end
  end

  def with_mcp_authorization(session)
    with_lock do
      return unless sessions.exists?(session.id) && github_access_available?

      # A new grant must not inherit metadata from an approval that expired before daily cleanup.
      mcp_connections.prune
      yield
    end
  end

  def active_mcp_connections
    # An exchange revokes the grant and creates a token in one transaction. Read grants first.
    grants = mcp_grants.where(revoked_at: nil).includes(:application).reject(&:expired?)
    tokens = mcp_tokens.where(revoked_at: nil).includes(:application)
    clients = (grants + tokens).sort_by(&:created_at).reverse.group_by(&:application)
    saved = mcp_connections.where(application: clients.keys).index_by(&:application_id)
    clients.map do |client, credentials|
      connection = saved[client.id]
      diagnostics = credentials.any? { it.scopes.include?(MCPClient::DIAGNOSTICS) }
      MCPConnection::Summary.new(application: client, diagnostics:, name: connection&.name, last_used_at: connection&.last_used_at)
    end
  end

  def rename_mcp_connection(application_id, name)
    with_lock do
      pending = mcp_grants.where(application_id:, revoked_at: nil)
      raise ActiveRecord::RecordNotFound unless mcp_tokens.exists?(application_id:, revoked_at: nil) || pending.any? { !it.expired? }

      mcp_connections.find_or_initialize_by(application_id:).tap { it.update(name:) }
    end
  end

  def record_mcp_use!(token)
    application_id = token.application_id
    minute = Time.current.beginning_of_minute
    return if mcp_connections.exists?(application_id:, last_used_at: minute..)

    with_lock do
      return unless mcp_tokens.exists?(id: token.id, revoked_at: nil)

      connection = mcp_connections.find_or_initialize_by(application_id:)
      connection.update!(last_used_at: minute) unless connection.last_used_at && connection.last_used_at >= minute
    end
  end

  def revoke_mcp_connection!(application_id)
    with_lock do
      mcp_grants.where(application_id:, revoked_at: nil).update_all(revoked_at: Time.current)
      mcp_tokens.where(application_id:, revoked_at: nil).update_all(revoked_at: Time.current)
      mcp_connections.where(application_id:).delete_all
    end
  end

  has_many :mcp_grants, class_name: "Doorkeeper::AccessGrant", foreign_key: :resource_owner_id, dependent: :delete_all
  has_many :mcp_tokens, class_name: "Doorkeeper::AccessToken", foreign_key: :resource_owner_id, dependent: :delete_all
  has_many :mcp_connections, dependent: :delete_all
  has_many :sessions, dependent: :destroy
  has_many :cli_sessions, dependent: :delete_all
  has_many :cli_device_authorizations, dependent: :delete_all

  validates :github_id, presence: true, uniqueness: true
  validates :login, presence: true

  def self.from_developer_login(login)
    return unless login == "demo"

    find_by(github_id: DEMO_GITHUB_ID, login:, github_access_token: nil, github_refresh_token: nil)&.tap do |user|
      user.access.prime_demo
    end
  end

  def self.from_omniauth!(auth_hash, started_at: nil)
    auth = auth_hash.with_indifferent_access
    info = auth.fetch(:info)
    credentials = auth.fetch(:credentials)

    Erasure.with_owner(auth[:uid].to_i) do
      deletions = Erasure.where(owner_key: Erasure.key(:owner, auth[:uid].to_i)).where.not(user_record_id: nil)
      raise Erasure::Pending if deletions.where("completed_at IS NULL OR completed_at >= ?", Time.at(started_at.to_f)).exists?
      user = find_or_initialize_by(github_id: auth[:uid].to_i)
      user.update!(
        login: info[:nickname],
        name: info[:name],
        avatar_url: info[:image],
        github_access_token: credentials[:token],
        github_refresh_token: credentials[:refresh_token],
        github_token_expires_at: credentials[:expires_at] ? Time.at(credentials[:expires_at]) : nil
      )
      if user.previously_new_record? && Rails.configuration.x.signup_notifications.recipient.present?
        SignupNotificationJob.enqueue_after_commit(user)
      end
      user
    end
  end

  def deliver_signup_notification
    settings = Rails.configuration.x.signup_notifications
    return if settings.recipient.blank?

    ResendClient.new(api_key: settings.api_key).send_email(
      from: settings.sender, to: settings.recipient, idempotency_key: "signup/#{id}",
      subject: I18n.t("signup_notification.subject", login:),
      text: I18n.t("signup_notification.body", login:, profile: "https://github.com/#{login}", time: created_at.utc.iso8601)
    )
  end

  def github_client
    refresh_github_token_if_needed
    GitHub::API::AccessTokenRESTClient.new(github_access_token)
  end

  def github_token_usable?
    refresh_github_token_if_needed
    github_access_token.present?
  end

  def refresh_github_token_if_needed
    return unless github_token_refresh_due?

    with_lock do
      return unless github_token_refresh_due?

      perform_github_token_refresh
    end
  end

  def access(fresh: false)
    return User::Access.new(self, fresh: true) if fresh && !demo?

    @access ||= User::Access.new(self)
  end

  def forget_github_tokens!
    update!(github_access_token: nil, github_refresh_token: nil, github_token_expires_at: nil)
  end

  # Revoking the GitHub App authorization signs the user out everywhere but keeps their
  # account, because the installations and repositories they configured belong to their owners.
  def revoke_github_authorization!
    with_lock do
      forget_github_tokens!
      cli_device_authorizations.delete_all
      cli_sessions.delete_all
      mcp_grants.delete_all
      mcp_tokens.delete_all
      mcp_connections.delete_all
      sessions.destroy_all
    end
  end

  private

  def demo?
    Rails.env.development? && github_id == DEMO_GITHUB_ID
  end

  def perform_github_token_refresh
    response = GitHub::API::OAuthClient.new.refresh_access_token(github_refresh_token)

    if response.error.present?
      Rails.logger.warn("[User] Clearing unusable GitHub OAuth token for user #{id}: #{response.error}")
      forget_github_tokens!
    else
      update!(
        github_access_token: response.access_token,
        github_refresh_token: response.refresh_token,
        github_token_expires_at: response.expires_in.to_i.seconds.from_now
      )
    end
  end

  def github_token_refresh_due?
    github_refresh_token.present? &&
      github_token_expires_at.present? &&
      github_token_expires_at <= 1.minute.from_now
  end
end

# == Schema Information
#
# Table name: users
# Database name: primary
#
#  id                      :uuid             not null, primary key
#  avatar_url              :string
#  github_access_token     :text
#  github_refresh_token    :text
#  github_token_expires_at :datetime
#  login                   :string           not null
#  name                    :string
#  created_at              :datetime         not null
#  updated_at              :datetime         not null
#  github_id               :bigint           not null
#
# Indexes
#
#  index_users_on_github_id  (github_id) UNIQUE
#
