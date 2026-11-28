class GitHubInstallation < ApplicationRecord
  class SuspendedError < StandardError
  end

  belongs_to :account, polymorphic: true

  has_many :repositories,
    foreign_key: :github_installation_id,
    dependent: :destroy
  has_many :user_github_installations,
    class_name: "UserGitHubInstallation",
    foreign_key: :github_installation_id,
    dependent: :destroy
  has_many :users, through: :user_github_installations

  validates :github_id, presence: true, uniqueness: true

  scope :personal, -> { where(account_type: "GitHubUser") }
  scope :active, -> { where(suspended_at: nil) }
  scope :suspended, -> { where.not(suspended_at: nil) }

  def self.upsert_from_webhook!(installation_payload)
    account_payload = installation_payload[:account]
    return unless account_payload

    account_type = account_payload[:type]
    account = case account_type
    when "Organization"
      GitHubOrganization.upsert_from_payload(account_payload)
      GitHubOrganization.find_by(github_id: GitHub::Identity.id(account_payload))
    when "User"
      GitHubUser.upsert_from_payload(account_payload)
      GitHubUser.find_by(github_id: GitHub::Identity.id(account_payload))
    end

    upsert(
      {
        github_id: installation_payload[:id],
        account_id: account.id,
        account_type: account.class.name,
        html_url: installation_payload[:html_url],
        suspended_at: installation_payload[:suspended_at],
        default_access_tokens_url: installation_payload[:access_tokens_url],
        repository_selection: installation_payload[:repository_selection],
        permissions: installation_payload[:permissions] || {},
        github_created_at: installation_payload[:created_at],
        github_updated_at: installation_payload[:updated_at]
      },
      unique_by: :github_id
    )

    find_by(github_id: installation_payload[:id])
  end

  def self.for_github_owner(id)
    where(account: GitHubOrganization.where(github_id: id)).or(where(account: GitHubUser.where(github_id: id)))
  end

  def personal?
    account_type == "GitHubUser"
  end

  def suspended?
    suspended_at?
  end

  def active?
    !suspended?
  end

  def withdraw_pending_enrollments!
    affected = Consumer.where.not(enrollment_id: nil)
    apps = affected.where(repository: repositories)
    producers = affected.where(library: Library.where(repository: repositories))
    Execution.where(consumer: apps.or(producers), status: "pending").find_each { |execution| execution.finish!("incomplete", "coverage_changed") }
  end

  def sync_repositories
    with_lock do
      return if suspended?
      with_rest_client do |client|
        ids = client.list_app_installation_repositories.repositories.map do |payload|
          Repository.upsert_from_webhook!(payload, self)
          payload.id
        end
        repositories.where.not(github_id: ids).destroy_all
        repositories.active.find_each { |repo| DiscoveryJob.perform_later(repo) } if Library.where(repository: repositories).exists?
      end
    end
  end

  def with_rest_client
    raise SuspendedError, github_id if suspended?
    yield rest_client
  rescue Octokit::Unauthorized
    @access_token = nil
    yield rest_client
  end

  private

  def rest_client
    GitHub::API::AccessTokenRESTClient.new(access_token)
  end

  def access_token
    @access_token ||= begin
      app_client = GitHub::API::BearerTokenRESTClient.new
      response = app_client.create_app_installation_access_token(github_id)
      response.token
    end
  end
end

# == Schema Information
#
# Table name: github_installations
# Database name: primary
#
#  id                        :uuid             not null, primary key
#  account_type              :string           not null
#  default_access_tokens_url :string
#  github_created_at         :datetime
#  github_updated_at         :datetime
#  html_url                  :string
#  permissions               :jsonb            not null
#  repository_selection      :string
#  suspended_at              :datetime
#  created_at                :datetime         not null
#  updated_at                :datetime         not null
#  account_id                :uuid             not null
#  github_id                 :integer          not null
#
# Indexes
#
#  index_github_installations_on_account_type_and_account_id  (account_type,account_id)
#  index_github_installations_on_github_id                    (github_id) UNIQUE
#
