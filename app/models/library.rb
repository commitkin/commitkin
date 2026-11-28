class Library < ApplicationRecord
  belongs_to :repository
  has_many :consumers, dependent: :destroy
  has_many :compatibility_runs, dependent: :destroy
  validates :repository_id, uniqueness: true
  validates :name, format: { with: /\A[a-zA-Z0-9][a-zA-Z0-9_.-]*\z/ }
  validates :gemspec_path, format: { with: %r{\A(?:[\w-]+/)*[\w.-]+\.gemspec\z} }

  def discover
    repository.github_installation.repositories.active.find_each { |repo| DiscoveryJob.perform_later(repo) }
  end

  def verified_consumers_visible_to(repositories)
    consumers.enabled.where(repository: repositories.select(:id))
      .includes(repository: { github_installation: :account }).order(:repository_id, :lockfile)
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
#  index_libraries_on_repository_id  (repository_id)
#  one_library_per_repository        (repository_id) UNIQUE
#
# Foreign Keys
#
#  fk_rails_...  (repository_id => repositories.id)
#
