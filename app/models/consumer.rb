require "shellwords"

class Consumer < ApplicationRecord
  belongs_to :library
  belongs_to :repository
  has_many :executions, dependent: :nullify
  scope :enabled, -> { where(state: "enabled") }
  validates :command, length: { maximum: 512 }, allow_nil: true
  validates :command, presence: true, if: :configuration_key?
  validate :same_installation
  validate :test_command, if: :command?
  before_destroy :withdraw_pending, prepend: true

  def verify!(command)
    with_lock do
      withdraw_pending
      update!(command: command, state: "verifying", configuration_key: SecureRandom.uuid)
      producer = library.repository
      sha = producer.github_installation.with_rest_client { |api| api.branch(producer.full_name, producer.default_branch).commit.sha }
      execution = executions.create!(configuration_key: configuration_key, base_sha: sha, candidate_sha: sha, locked_version: version, command: self.command)
      DispatchJob.perform_later(execution)
    end
  end

  def disable!
    with_lock do
      withdraw_pending
      update!(state: "discovered", configuration_key: nil, command: nil)
    end
  end

  private

  def withdraw_pending
    executions.where(status: "pending").each { |e| e.finish!("incomplete", "coverage_changed") }
  end

  def same_installation
    errors.add(:repository, :invalid) if repository && library && repository.github_installation_id != library.repository.github_installation_id
  end

  def test_command
    args = Shellwords.split(command)
    valid = args.first(3) == %w[bundle exec rspec] || args.first(4) == %w[bundle exec rails test] ||
      args.first(4) == %w[bundle exec rake test] || args.first(2) == %w[bin/rails test]
    errors.add(:command, :invalid) unless valid && args.exclude?("--dry-run")
  rescue ArgumentError
    errors.add(:command, :invalid)
  end
end

# == Schema Information
#
# Table name: consumers
# Database name: primary
#
#  id                :uuid             not null, primary key
#  command           :string
#  configuration_key :string
#  direct            :boolean          not null
#  lockfile          :string           not null
#  state             :string           default("discovered"), not null
#  verified_at       :datetime
#  version           :string           not null
#  created_at        :datetime         not null
#  updated_at        :datetime         not null
#  library_id        :uuid             not null
#  repository_id     :uuid             not null
#
# Indexes
#
#  index_consumers_on_library_id                                 (library_id)
#  index_consumers_on_library_id_and_repository_id_and_lockfile  (library_id,repository_id,lockfile) UNIQUE
#  index_consumers_on_repository_id                              (repository_id)
#
# Foreign Keys
#
#  fk_rails_...  (library_id => libraries.id)
#  fk_rails_...  (repository_id => repositories.id)
#
