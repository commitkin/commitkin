class GitHubInstallation < ApplicationRecord
  class SuspendedError < StandardError
  end

  # Installation tokens last an hour. They stay in process memory rather than the shared
  # database cache so they are never written to disk in plain text.
  TOKENS = ActiveSupport::Cache::MemoryStore.new(expires_in: 50.minutes)

  belongs_to :account, class_name: "GitHubAccount"
  has_many :repositories, dependent: :destroy
  has_many :libraries, through: :repositories

  validates :github_id, presence: true, uniqueness: true

  scope :active, -> { where(suspended_at: nil) }

  # An app is installed at most once per account. If a deletion webhook was missed, the stale
  # installation is replaced by the one GitHub now reports.
  def self.upsert_from_payload!(payload)
    owner = payload.fetch(:account)
    Erasure.with_owner(owner.fetch(:id)) do
      return if Erasure.exists?(installation_key: Erasure.key(:installation, payload.fetch(:id)))
      history = Erasure.where(owner_key: Erasure.key(:owner, owner.fetch(:id)))
      raise Erasure::Pending if history.unfinished.exists?
      previous = joins(:account).find_by(github_accounts: { github_id: owner[:id] })
      if previous&.github_id != payload[:id] && (previous || history.exists?)
        client = GitHub::API::BearerTokenRESTClient.new
        current = GitHub::API.unless_denied do
          owner[:type] == "User" ? client.find_user_installation(owner[:login]) : client.find_organization_installation(owner[:login])
        end
        return unless current && current.id == payload[:id] && current.account.id == owner[:id]
      end
      account = GitHubAccount.upsert_from_payload!(owner, installing: true)
      where(account:).where.not(github_id: payload.fetch(:id)).destroy_all
      installation = find_or_initialize_by(github_id: payload.fetch(:id))
      installation.update!(account:, suspended_at: payload[:suspended_at])
      installation
    end
  end

  def self.find_from_webhook(payload)
    find_by(github_id: payload.dig(:installation, :id))
  end

  # Re-reads every installation of the App and its repositories, for example after missed webhooks.
  def self.sync_all
    GitHub::API::BearerTokenRESTClient.new.find_app_installations.each do |payload|
      installation = upsert_from_payload!(payload.to_attrs)
      next unless installation
      installation.sync_repositories
      yield installation
    end
    User::Access.expire_all
  end

  def suspended?
    suspended_at?
  end

  def active?
    !suspended?
  end

  def withdraw_pending_executions!
    affected = Consumer.where.not(enrollment_id: nil)
    apps = affected.where(repository: repositories)
    producers = affected.where(library: libraries)
    Execution.pending.where(consumer: apps.or(producers)).find_each { |execution| execution.finish!("incomplete", "coverage_changed") }
  end

  def sync_repositories
    with_lock do
      return if suspended?
      with_rest_client do |client|
        ids = client.list_app_installation_repositories.repositories.map do |payload|
          Repository.upsert_from_payload!(payload, self)
          payload.id
        end
        repositories.where.not(github_id: ids).destroy_all
        repositories.active.find_each { |repo| DiscoveryJob.perform_later(repo) } if libraries.exists?
      end
    end
  end

  # Yields once. A revoked token is evicted and the error re-raised, so callers never repeat
  # side effects; jobs retry with a fresh token.
  def with_rest_client
    raise SuspendedError, github_id if suspended?
    yield GitHub::API::AccessTokenRESTClient.new(access_token)
  rescue Octokit::Unauthorized
    TOKENS.delete(github_id)
    raise
  end

  private

  def access_token
    TOKENS.fetch(github_id) do
      GitHub::API::BearerTokenRESTClient.new.create_app_installation_access_token(github_id).token
    end
  end
end

# == Schema Information
#
# Table name: github_installations
# Database name: primary
#
#  id           :uuid             not null, primary key
#  suspended_at :datetime
#  created_at   :datetime         not null
#  updated_at   :datetime         not null
#  account_id   :uuid             not null
#  github_id    :bigint           not null
#
# Indexes
#
#  index_github_installations_on_account_id  (account_id) UNIQUE
#  index_github_installations_on_github_id   (github_id) UNIQUE
#
# Foreign Keys
#
#  fk_rails_...  (account_id => github_accounts.id)
#
