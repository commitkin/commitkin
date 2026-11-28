class User < ApplicationRecord
  encrypts :github_access_token
  encrypts :github_refresh_token

  def self.for_cli_token(token)
    return unless /\Ack_[0-9a-f]{64}\z/.match?(token)

    find_by(cli_token_digest: Digest::SHA256.hexdigest(token))
  end

  def rotate_cli_token!
    token = "ck_#{SecureRandom.hex(32)}"
    update!(cli_token_digest: Digest::SHA256.hexdigest(token))
    token
  end

  belongs_to :github_user

  has_many :sessions, dependent: :destroy
  has_many :user_github_installations, dependent: :destroy
  has_many :github_installations, through: :user_github_installations
  has_many :repositories, through: :github_installations
  has_many :owned_github_installations,
    -> { personal },
    class_name: "GitHubInstallation",
    primary_key: :github_user_id,
    foreign_key: :account_id,
    dependent: :destroy

  validates :github_user_id, presence: true, uniqueness: true
  validates :github_id, presence: true, uniqueness: true

  def self.from_omniauth!(auth_hash)
    auth = auth_hash.with_indifferent_access
    info = auth[:info] || {}
    credentials = auth[:credentials] || {}

    github_id = auth[:uid].to_i
    user = find_or_initialize_by(github_id:)
    new_user = user.new_record?
    user.name = info[:name]
    user.email = info[:email]
    user.avatar_url = info[:image]
    user.github_access_token = credentials[:token]
    user.github_refresh_token = credentials[:refresh_token]
    user.github_token_expires_at = credentials[:expires_at] ? Time.at(credentials[:expires_at]) : nil

    client = Octokit::Client.new(access_token: user.github_access_token)
    github_user_data = client.user
    user_payload = {
      id: github_id,
      node_id: github_user_data.node_id,
      login: info[:nickname],
      avatar_url: info[:image],
      type: "User"
    }

    github_user_uuid = GitHubUser.upsert_from_payload(user_payload)
    user.github_user_id = github_user_uuid
    user.github_id = github_id
    user.save!

    if new_user
      Rails.event.notify(
        "user.created",
        distinct_id: user.id,
        user_id: user.id
      )
      AdminMailer.with(user:).user_created.deliver_later
    end

    user
  end

  def self.sync_all_installations
    find_each { |user| UserInstallationsSyncJob.perform_later(user) }
  end

  def github_client
    refresh_github_token_if_needed
    Octokit::Client.new(
      access_token: github_access_token,
      user_agent: "Commitkin"
    )
  end

  def github_token_usable?
    refresh_github_token_if_needed
    github_access_token.present?
  end

  def accessible_repositories
    return repositories.none unless github_token_usable?

    ids = github_installations.active.flat_map do |installation|
      github_client.find_installation_repositories_for_user(installation.github_id).repositories.map(&:id)
    rescue Octokit::TooManyRequests
      raise
    rescue Octokit::NotFound, Octokit::Forbidden, Octokit::Unauthorized
      []
    end
    repositories.where(github_id: ids)
  end

  def sync_installations
    UserInstallationsSynchronizer.new(self).sync
  end

  def installations_synced?
    installations_synced_at.present?
  end

  def mark_installations_synced!
    update!(installations_synced_at: Time.current)
    broadcast_refresh_to(self, :installations)
  end

  private

  def refresh_github_token_if_needed
    return unless github_token_refresh_due?

    response = GitHub::API::OAuthClient.new.refresh_access_token(github_refresh_token)

    if response.error.present?
      Rails.logger.warn("[User] Clearing unusable GitHub OAuth token for user #{id}: #{response.error}")
      update!(github_access_token: nil, github_refresh_token: nil, github_token_expires_at: nil)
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
#  cli_token_digest        :string
#  email                   :string
#  github_access_token     :text
#  github_refresh_token    :text
#  github_token_expires_at :datetime
#  installations_synced_at :datetime
#  name                    :string
#  created_at              :datetime         not null
#  updated_at              :datetime         not null
#  github_id               :bigint           not null
#  github_user_id          :uuid             not null
#
# Indexes
#
#  index_users_on_cli_token_digest  (cli_token_digest) UNIQUE WHERE (cli_token_digest IS NOT NULL)
#  index_users_on_github_id         (github_id) UNIQUE
#  index_users_on_github_user_id    (github_user_id) UNIQUE
#
# Foreign Keys
#
#  fk_rails_...  (github_user_id => github_users.id)
#
