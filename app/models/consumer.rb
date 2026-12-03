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
  FRAMEWORKS = { "npm" => %w[node jest vitest], "python" => %w[pytest unittest] }.freeze
  validates :framework, inclusion: { in: ->(consumer) { consumer.frameworks } }, if: -> { frameworks.any? && command? }

  def frameworks
    FRAMEWORKS.fetch(library&.ecosystem, [])
  end
  validates :command, length: { maximum: 512 }, allow_nil: true
  validates :command, presence: true, if: :configuration_key?
  validate :same_installation, if: -> { new_record? || will_save_change_to_library_id? || will_save_change_to_repository_id? || will_save_change_to_enrollment_id? }
  validate :test_command, if: :command?
  before_destroy :refresh_public_checks, if: :enrollment_id?, prepend: true
  before_destroy :withdraw_pending, prepend: true

  # Consumers in repositories the viewer can see, whose gem the viewer can also see unless an
  # enrollment brought them in.
  def self.visible_to(repositories)
    in_view = where(repository: repositories)
    in_view.where(library: Library.where(repository: repositories)).or(in_view.where.not(enrollment_id: nil))
  end

  def command_arguments
    Shellwords.split(command)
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

  def phpunit_command?(args)
    args.shift if args.first == "php"
    return false unless %w[vendor/bin/phpunit ./vendor/bin/phpunit].include?(args.shift)
    until args.empty?
      value = args.shift
      if value.match?(/\A(?:--filter|--testsuite|--configuration|-c)(?:=|\z)/)
        value = value.split("=", 2)[1] || args.shift
        return false if value.blank? || value.start_with?("-")
      elsif !value.match?(%r{\A[\w./-]+\z}) || value.start_with?("/", "-") || value.split("/").include?("..")
        return false
      end
    end
    true
  end

  def cargo_test_command?(args)
    return false unless args.shift(2) == %w[cargo test]
    filter = false
    until args.empty?
      arg = args.shift
      case arg
      when "--" then return (args - %w[--exact --ignored --include-ignored]).empty?
      when "--lib", "--tests", "--all-features", "--no-default-features"
      when /\A(?:--features|-F|--test)(?:=(.*))?\z/
        value = Regexp.last_match(1) || args.shift
        return false if value.blank? || value.start_with?("-")
      else
        return false if filter || arg.start_with?("-")
        filter = true
      end
    end
    true
  end

  def go_test_command?(args)
    return false unless args.shift(2) == %w[go test]
    until args.empty?
      arg = args.shift
      case arg
      when /\A-(?:v|race|short)(?:=(?:true|false))?\z/
      when /\A-(?:run|tags|timeout)(?:=(.*))?\z/
        value = Regexp.last_match(1) || args.shift
        return false if value.blank? || value.start_with?("-")
      else
        return false unless arg.match?(%r{\A(?:\.|\./[\w./~-]+|\w[\w./~-]*)\z}) &&
          arg.split("/").exclude?("..") && %w[all std cmd].exclude?(arg)
      end
    end
    true
  end

  def test_command
    args = Shellwords.split(command)
    if library&.php?
      errors.add(:command, :invalid) unless phpunit_command?(args)
      return
    end
    if library&.rust?
      errors.add(:command, :invalid) unless cargo_test_command?(args)
      return
    end
    if library&.go?
      errors.add(:command, :invalid) unless go_test_command?(args)
      return
    end
    if library&.python?
      valid = (framework == "pytest" && args.first == "pytest") || args.first(3) == [ "python", "-m", framework ]
      errors.add(:command, :invalid) unless valid
      return
    end
    if library&.npm?
      valid = args.first(2) == %w[npm test] || (args.first(2) == %w[npm run] && args[2].to_s.match?(/\A[\w:-]+\z/)) ||
        (framework == "node" && args.first(2) == %w[node --test])
      errors.add(:command, :invalid) unless valid
      return
    end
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
