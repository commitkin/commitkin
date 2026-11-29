class Library < ApplicationRecord
  belongs_to :repository
  has_many :consumers, dependent: :destroy
  has_many :comparisons, dependent: :destroy
  validates :repository_id, uniqueness: true
  validates :name, format: { with: /\A[a-zA-Z0-9][a-zA-Z0-9_.-]*\z/ }
  validates :gemspec_path, format: { with: %r{\A(?:[\w-]+/)*[\w.-]+\.gemspec\z} }

  # Whether each setup step is done: the App reaches another repository, a lockfile there uses
  # the gem, and a consumer's test command has been verified.
  def setup_checklist
    { install: repository.github_installation.repositories.active.where.not(id: repository_id).exists?,
      discover: consumers.exists?, verify: consumers.enabled.exists? }
  end

  def discover
    repository.github_installation.repositories.active.find_each { |repo| DiscoveryJob.perform_later(repo) }
  end

  # Enabled consumers whose authorization still holds; a fork PR runs only where the app allows forks.
  def eligible_consumers(fork:)
    authorized = consumers.enabled.authorized.includes(:repository, :enrollment).to_a
    fork ? authorized.select { it.enrollment&.allow_forks? } : authorized
  end

  def verified_consumers_visible_to(repositories)
    verified = consumers.enabled.authorized
    public_apps = verified.where.not(enrollment_id: nil).where(repository: Repository.active.where(private: false))
    verified.where(repository: repositories.select(:id)).or(public_apps)
      .includes(:enrollment, repository: { github_installation: :account }).order(:repository_id, :lockfile)
      .select { |consumer| !consumer.enrollment_id? || consumer.repository.github_visibility_matches? }
  end
end

# == Schema Information
#
# Table name: libraries
# Database name: primary
#
#  id            :uuid             not null, primary key
#  gemspec_path  :string           not null
#  name          :string           not null
#  created_at    :datetime         not null
#  updated_at    :datetime         not null
#  repository_id :uuid             not null
#
# Indexes
#
#  index_libraries_on_repository_id  (repository_id) UNIQUE
#
# Foreign Keys
#
#  fk_rails_...  (repository_id => repositories.id)
#
