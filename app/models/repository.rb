class Repository < ApplicationRecord
  belongs_to :github_installation
  has_many :libraries, dependent: :destroy
  has_many :consumers, dependent: :destroy

  has_many :producer_enrollments, class_name: "Enrollment", primary_key: :github_id, foreign_key: :producer_github_id, dependent: :destroy
  has_many :app_enrollments, class_name: "Enrollment", primary_key: :github_id, foreign_key: :consumer_github_id, dependent: :destroy

  validates :github_id, presence: true, uniqueness: true
  validates :node_id, presence: true, uniqueness: true
  validates :name, presence: true
  validates :private, inclusion: { in: [ true, false ] }

  scope :active, -> { where(archived: false) }
  scope :archived, -> { where(archived: true) }

  def self.upsert_from_webhook!(repository_payload, installation)
    transaction do
      private_repo = repository_payload[:visibility] ? repository_payload[:visibility] != "public" : repository_payload[:private]
      prior = lock.find_by(github_id: repository_payload[:id])
      if prior && prior.github_installation_id != installation.id
        prior.app_enrollments.destroy_all
        prior.producer_enrollments.destroy_all
        prior.consumers.destroy_all
        prior.libraries.destroy_all
      elsif prior && prior.private? != private_repo
        prior.app_enrollments.each(&:pause!)
        prior.producer_enrollments.destroy_all if private_repo
      end
      upsert(
        {
          github_id: repository_payload[:id],
          node_id: repository_payload[:node_id],
          name: repository_payload[:name],
          private: private_repo,
          github_installation_id: installation.id,
          default_branch: repository_payload[:default_branch],
          archived: repository_payload[:archived] || false
        },
        unique_by: :github_id
      )
    end
  end

  def with_current_installation
    installation_id = github_installation_id
    with_lock do
      raise ActiveRecord::RecordNotFound unless github_installation_id == installation_id && !archived? && github_installation.active?
      yield
    end
  end

  # Webhooks can arrive after a repository changes ownership or visibility. Pages may use a
  # briefly cached answer; anything that dispatches work or publishes a result passes fresh: true.
  def github_visibility_matches?(fresh: false)
    return false if archived? || github_installation.suspended?

    Rails.cache.fetch([ "github-visibility", id, updated_at, private? ], expires_in: User::Access::TTL, force: fresh) do
      remote = GitHub::API.unless_denied { github_installation.with_rest_client { |api| api.repository(full_name) } }
      visibility = private? ? %w[private internal] : %w[public]
      remote.present? && remote.id == github_id && remote.owner.id == github_installation.account.github_id &&
        !remote.archived && visibility.include?(remote.visibility)
    end
  rescue Octokit::Unauthorized
    false
  end

  def refresh_open_checks
    libraries.each do |library|
      github_installation.with_rest_client do |client|
        client.pull_requests(full_name, state: "open", base: default_branch).each do |pr|
          PullRequestCheckJob.perform_later(library, pr.number)
        end
      end
    end
  end

  def owner
    github_installation.account.login
  end

  def full_name
    "#{owner}/#{name}"
  end
end

# == Schema Information
#
# Table name: repositories
# Database name: primary
#
#  id                     :uuid             not null, primary key
#  archived               :boolean          default(FALSE), not null
#  default_branch         :string
#  discovery_libraries    :string
#  discovery_sha          :string
#  lockfile_digest        :string
#  name                   :string           not null
#  private                :boolean          default(FALSE), not null
#  created_at             :datetime         not null
#  updated_at             :datetime         not null
#  github_id              :integer          not null
#  github_installation_id :uuid             not null
#  node_id                :string           not null
#
# Indexes
#
#  index_repositories_on_github_id               (github_id) UNIQUE
#  index_repositories_on_github_installation_id  (github_installation_id)
#  index_repositories_on_node_id                 (node_id) UNIQUE
#
# Foreign Keys
#
#  fk_rails_...  (github_installation_id => github_installations.id)
#
