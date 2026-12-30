require "shellwords"

class Consumer < ApplicationRecord
  belongs_to :enrollment, optional: true
  belongs_to :library
  belongs_to :repository
  has_many :executions, dependent: :nullify
  has_many :comparisons, -> { distinct }, through: :executions

  # Open consumer pages refetch through their viewer's own access when verification finishes.
  broadcasts_refreshes
  enum :state, %w[discovered verifying enabled setup_failed].index_by(&:itself), validate: true

  # The query form of authorized?: an internal consumer shares its library's installation, and an
  # enrolled one belongs to an active enrollment between exactly these two repositories.
  scope :authorized, -> {
    joins(<<~SQL).where(<<~SQL, Enrollment.active.where("enrollments.producer_github_id = consumer_producers.github_id AND enrollments.consumer_github_id = consumer_apps.github_id").select(:id))
      JOIN repositories consumer_apps ON consumer_apps.id = consumers.repository_id
      JOIN libraries consumer_libraries ON consumer_libraries.id = consumers.library_id
      JOIN repositories consumer_producers ON consumer_producers.id = consumer_libraries.repository_id
    SQL
      (consumers.enrollment_id IS NULL AND consumer_apps.github_installation_id = consumer_producers.github_installation_id)
      OR consumers.enrollment_id IN (?)
    SQL
  }
  delegate :frameworks, to: :library
  validates :framework, inclusion: { in: ->(consumer) { consumer.frameworks } }, if: -> { frameworks.any? && command? }
  validates :command, length: { maximum: 512 }, allow_nil: true
  validates :command, presence: true, if: :configuration_key?
  validate :same_installation, if: -> { new_record? || will_save_change_to_library_id? || will_save_change_to_repository_id? || will_save_change_to_enrollment_id? }
  validate :test_command, if: :command?
  before_destroy :erase_execution_details, prepend: true
  before_destroy :refresh_public_checks, if: :enrollment_id?, prepend: true
  before_destroy :withdraw_pending, prepend: true

  # Consumers in repositories the viewer can see, whose package the viewer can also see unless an
  # enrollment brought them in.
  def self.visible_to(repositories)
    in_view = where(repository: repositories)
    in_view.where(library: Library.where(repository: repositories)).or(in_view.where.not(enrollment_id: nil))
  end

  def command_arguments
    Shellwords.split(command)
  end

  def matched_setup_recipe
    SetupRecipe.latest_for_consumer_repo(library.ecosystem, repository.full_name)
  end

  # Explicit consumer configuration always takes precedence over shared setup recipe defaults.
  def effective_command(setup_recipe: matched_setup_recipe)
    command.presence || setup_recipe&.test_cmd.presence
  end

  def effective_framework(setup_recipe: matched_setup_recipe)
    return framework if framework.present?
    return if frameworks.empty? || setup_recipe.nil?

    inferred_framework(setup_recipe.test_cmd)
  end

  def accepts_recipe_command?(setup_recipe)
    return false if setup_recipe&.test_cmd.blank?

    args = Shellwords.split(setup_recipe.test_cmd)
    candidate_framework = effective_framework(setup_recipe:) || frameworks.first
    library.test_command?(args, candidate_framework)
  rescue ArgumentError
    false
  end

  def native_ci_workdir
    dir = File.dirname(lockfile.to_s)
    dir unless dir.blank? || dir == "."
  end

  def latest_verification
    executions.verification.order(created_at: :desc).first
  end

  def verify!(command, framework: nil)
    with_lock do
      raise ActiveRecord::RecordNotFound unless authorized?
      if discovery_issue?
        errors.add(:base, discovery_issue.to_sym)
        raise ActiveRecord::RecordInvalid, self
      end
      withdraw_pending
      update!(framework: frameworks.any? ? framework : nil, command: command, state: :verifying, configuration_key: SecureRandom.uuid)
      producer = library.repository
      sha = producer.github_installation.with_rest_client { |api| api.branch(producer.full_name, producer.default_branch).commit.sha }
      execution = executions.create!(kind: :verification, configuration_key:, base_sha: sha, candidate_sha: sha, locked_version:, command: self.command)
      DispatchJob.perform_later(execution)
    end
  end

  def disable!
    with_lock do
      withdraw_pending
      update!(state: :discovered, configuration_key: nil, command: nil, framework: nil)
    end
  end

  def authorized?
    return repository.github_installation_id == library.repository.github_installation_id unless enrollment_id

    enrollment.active? && enrollment.producer_github_id == library.repository.github_id &&
      enrollment.consumer_github_id == repository.github_id && enrollment.lockfile == lockfile
  end

  private

  def refresh_public_checks
    comparisons.find_each { PublishCheckJob.perform_later(it) }
  end

  def withdraw_pending
    executions.pending.each { it.finish!("incomplete", "coverage_changed") }
  end

  def same_installation
    errors.add(:repository, :invalid) if repository && library && !authorized?
  end

  def test_command
    errors.add(:command, :invalid) unless library.test_command?(Shellwords.split(command), framework)
  rescue ArgumentError
    errors.add(:command, :invalid)
  end

  def erase_execution_details
    Execution.erase_consumer_details!(executions)
  end

  def inferred_framework(test_cmd)
    args = Shellwords.split(test_cmd.to_s)
    if library.ecosystem == "python"
      return "pytest" if args.first == "pytest" || args.first(3) == %w[python -m pytest]
      return "unittest" if args.first(3) == %w[python -m unittest]
    elsif library.ecosystem == "npm"
      return "node" if args.first(2) == %w[node --test]
    end
    nil
  rescue ArgumentError
    nil
  end
end

# == Schema Information
#
# Table name: consumers
# Database name: primary
#
#  id                :uuid             not null, primary key
#  command           :string(512)
#  configuration_key :uuid
#  direct            :boolean
#  discovery_issue   :string
#  framework         :string
#  locked_version    :string           not null
#  lockfile          :string           not null
#  state             :enum             default("discovered"), not null
#  verified_at       :datetime
#  created_at        :datetime         not null
#  updated_at        :datetime         not null
#  enrollment_id     :uuid
#  library_id        :uuid             not null
#  repository_id     :uuid             not null
#
# Indexes
#
#  index_consumers_on_enrollment_id                              (enrollment_id)
#  index_consumers_on_library_id_and_repository_id_and_lockfile  (library_id,repository_id,lockfile) UNIQUE
#  index_consumers_on_repository_id                              (repository_id)
#
# Foreign Keys
#
#  fk_rails_...  ([enrollment_id, lockfile] => enrollments[id, lockfile])
#  fk_rails_...  (library_id => libraries.id)
#  fk_rails_...  (repository_id => repositories.id)
#
