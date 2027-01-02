require "shellwords"

class Execution < ApplicationRecord
  WORKFLOW = "commitkin-compatibility.yml"
  belongs_to :consumer, optional: true
  belongs_to :comparison, optional: true
  belongs_to :ecosystem_suite, optional: true

  enum :kind, %w[verification comparison].index_by(&:itself), validate: true
  enum :status, %w[pending pass regression observed_failure baseline_failure flaky incomplete].index_by(&:itself), validate: true

  after_update_commit -> { comparison.broadcast_refresh_later }, if: :comparison

  scope :internal, -> { where(advisory: false) }
  scope :advisory, -> { where(advisory: true) }

  scope :latest_attempts, -> {
    where(<<~SQL)
      NOT EXISTS (
        SELECT 1 FROM executions newer WHERE newer.comparison_id = executions.comparison_id
          AND newer.attempt > executions.attempt
          AND (newer.ecosystem_suite_id = executions.ecosystem_suite_id OR newer.consumer_id = executions.consumer_id)
      )
    SQL
  }

  def self.erase_detached_details!
    records = where(consumer: nil, ecosystem_suite: nil).where(<<~SQL)
      kind = 'verification' OR status = 'pending' OR command <> '' OR locked_version <> ''
      OR evidence <> '{}' OR substitution_evidence <> '{}' OR verdict_detail IS NOT NULL OR consumer_sha IS NOT NULL OR workflow_run_id IS NOT NULL
      OR runner_version IS NOT NULL OR runner_seconds IS NOT NULL
    SQL
    erase_consumer_details!(records)
  end

  def self.erase_consumer_details!(records)
    records.verification.delete_all
    history = records.comparison
    history.pending.update_all(status: "incomplete", reason: "coverage_changed", finished_at: Time.current)
    history.update_all(command: "", locked_version: "", consumer_sha: nil, workflow_run_id: nil,
      runner_version: nil, runner_seconds: nil, evidence: {}, substitution_evidence: {}, verdict_detail: nil, configuration_key: Arel.sql("gen_random_uuid()"))
  end

  # Settles executions whose runner cannot report anymore.
  def self.expire_overdue
    pending.where(dispatched_at: nil, created_at: ...15.minutes.ago).find_each { it.finish!("incomplete", "workflow_unavailable") }
    pending.where(started_at: nil, dispatched_at: ...30.minutes.ago).find_each { it.finish!("incomplete", "workflow_not_started") }
    pending.where(heartbeat_at: ...5.minutes.ago).find_each { it.finish!("incomplete", "runner_lost") }
    pending.where(started_at: ...100.minutes.ago).find_each { it.finish!("incomplete", "timed_out") }
  end

  # The runner reports each side's test attempts, and the failure output of any that failed.
  def attempts(side)
    evidence.fetch(side, [])
  end

  def selected_version(side = "base")
    attempts(side).first&.fetch("selected_version", nil)
  end

  def static_risk
    evidence["static_risk"]
  end

  def failures(side)
    attempts(side).pluck("failure").compact.uniq
  end

  def available?
    if ecosystem_suite
      repo = ecosystem_suite.repository
      return pending? && ecosystem_suite.enabled? && comparison.running? && comparison.library_id == ecosystem_suite.library_id &&
        configuration_key == ecosystem_suite.configuration_key && repo.github_installation.active? && !repo.archived?
    end

    pending? && consumer && configuration_key == consumer.configuration_key &&
      consumer.authorized? && (!comparison&.fork? || (comparison.fork_approved_at? && consumer.enrollment&.allow_forks?)) &&
      consumer.repository.github_installation.active? && !consumer.repository.archived? &&
      !consumer.library.repository.archived? && !(comparison&.superseded? || comparison&.conflict?)
  end

  def with_authenticated_workflow(claims)
    with_owner_lock do |owner|
      return false unless available? && workflow_run_id && claims["run_id"] == workflow_run_id.to_s &&
        claims["repository_id"] == owner.repository.github_id.to_s && claims["event_name"] == "workflow_dispatch" &&
        claims["run_attempt"] == "1" && claims["workflow_sha"] == consumer_sha &&
        claims["workflow_ref"] == "#{owner.repository.full_name}/.github/workflows/#{WORKFLOW}@refs/heads/#{owner.repository.default_branch}"

      yield
      true
    end
  end

  def repository_access?
    return true unless consumer&.enrollment_id?
    consumer.library.repository.github_visibility_matches?(fresh: true) && consumer.repository.github_visibility_matches?(fresh: true)
  end

  def dispatch!
    with_owner_lock do |owner|
      return unless pending? && !workflow_run_id
      return finish!("incomplete", "coverage_changed") unless available? && repository_access?
      repo = owner.repository
      repo.github_installation.with_rest_client do |api|
        revision = api.branch(repo.full_name, repo.default_branch).commit.sha
        response = api.post("repos/#{repo.full_name}/actions/workflows/#{WORKFLOW}/dispatches",
          ref: repo.default_branch, inputs: { execution: id },
          headers: { "X-GitHub-Api-Version" => "2026-03-10" })
        update!(workflow_run_id: Integer(response.workflow_run_id), consumer_sha: revision, dispatched_at: Time.current)
      end
    end
  rescue Octokit::NotFound, Octokit::Forbidden, Octokit::UnprocessableEntity => error
    raise if Octokit::RATE_LIMITED_ERRORS.any? { |klass| error.is_a?(klass) }
    finish!("incomplete", "workflow_unavailable")
  end

  def inputs
    return ecosystem_inputs if ecosystem_suite

    repo = consumer.repository
    library = consumer.library
    base, candidate = library.repository.github_installation.with_rest_client do |api|
      [ base_sha, candidate_sha ].map { |sha| api.archive_link(library.repository.full_name, ref: sha) }
    end
    archive = repo.github_installation.with_rest_client { |api| api.archive_link(repo.full_name, ref: consumer_sha) }
    recipe = consumer.matched_setup_recipe
    resolved_command = command.presence || consumer.effective_command(setup_recipe: recipe)
    payload = { **library.runner_package, base:, candidate:, consumer: archive,
      framework: consumer.effective_framework(setup_recipe: recipe),
      lockfile: consumer.lockfile, command: Shellwords.split(resolved_command.to_s), setup: verification? }
    payload[:setup_recipe] = recipe.to_recipe_hash.merge("id" => recipe.id) if recipe
    payload
  end

  def finish!(result, cause = nil, evidence: {}, require_access: false)
    with_owner_lock do |owner|
      return unless pending?
      if require_access && !(available? && repository_access?)
        result, cause, evidence = "incomplete", "coverage_changed", {}
      elsif require_access && comparison && consumer
        evidence["inputs"] = owner.library.runner_package.merge(framework: owner.framework, lockfile: owner.lockfile)
      end
      if ecosystem_suite
        self.verdict_detail = evidence["verdict"]
        self.substitution_evidence = evidence.fetch("packages", {})
      end
      update!(status: result, reason: cause, evidence: evidence, finished_at: Time.current, runner_seconds: evidence["seconds"])
      ecosystem_suite&.record_outcome!(result)
      if comparison
        PublishCheckJob.perform_later(comparison)
      elsif owner && configuration_key == owner.configuration_key
        owner.update!(state: result == "pass" ? "enabled" : "setup_failed")
        owner.touch(:verified_at) if result == "pass"
      end
    end
  end

  def start!(runner_version)
    return if started_at?

    now = Time.current
    update!(started_at: now, heartbeat_at: now, runner_version: runner_version&.first(64))
  end

  def heartbeat!
    update_columns(heartbeat_at: Time.current) if heartbeat_at.nil? || heartbeat_at < 1.minute.ago
  end

  def report!(payload)
    report = ecosystem_suite ? EcosystemEvidence.new(self, payload) : CompatibilityEvidence.new(payload)
    result, reason = report.verdict
    finish!(result, reason, evidence: report.to_h, require_access: true)
  end

  private

  def ecosystem_inputs
    suite = ecosystem_suite
    repo = suite.repository
    run = {
      suite: suite.name, repo: repo.full_name, mode: execution_mode,
      candidate_sha:, base_sha:, rolldown_ref: comparison.rolldown_ref,
      runtime: suite.runtime, timeout_minutes: suite.timeout_minutes, browsers: suite.browsers,
      downstream: suite.repository_full_name, branch: suite.branch, agent: suite.package_manager, config: suite.config
    }
    repo.github_installation.with_rest_client do |api|
      run[:snapshot] = api.archive_link(repo.full_name, ref: consumer_sha) if suite.config["adapter"]
      run[:candidate] = api.archive_link(repo.full_name, ref: candidate_sha)
      run[:base] = api.archive_link(repo.full_name, ref: base_sha) if execution_mode == "differential"
    end
    { **suite.library.runner_package, ecosystem_run: run }
  end

  # Verification and revocation lock the owner before its execution.
  def with_owner_lock
    transaction do
      owner = ecosystem_suite_id ? EcosystemSuite.lock.find_by(id: ecosystem_suite_id) : Consumer.lock.find_by(id: consumer_id)
      lock!
      yield owner
    end
  end
end

# == Schema Information
#
# Table name: executions
# Database name: primary
#
#  id                    :uuid             not null, primary key
#  advisory              :boolean          default(FALSE), not null
#  attempt               :integer          default(1), not null
#  base_sha              :string           not null
#  candidate_sha         :string           not null
#  command               :string           not null
#  configuration_key     :uuid             not null
#  consumer_sha          :string
#  dispatched_at         :datetime
#  evidence              :jsonb            not null
#  execution_mode        :string           default("differential"), not null
#  finished_at           :datetime
#  heartbeat_at          :datetime
#  kind                  :enum             not null
#  locked_version        :string           not null
#  reason                :string
#  runner_seconds        :integer
#  runner_version        :string
#  started_at            :datetime
#  status                :enum             default("pending"), not null
#  substitution_evidence :jsonb            not null
#  verdict_detail        :string
#  created_at            :datetime         not null
#  updated_at            :datetime         not null
#  comparison_id         :uuid
#  consumer_id           :uuid
#  ecosystem_suite_id    :uuid
#  workflow_run_id       :bigint
#
# Indexes
#
#  index_executions_on_comparison_consumer_attempt  (comparison_id,consumer_id,attempt) UNIQUE WHERE ((comparison_id IS NOT NULL) AND (consumer_id IS NOT NULL))
#  index_executions_on_comparison_suite_attempt     (comparison_id,ecosystem_suite_id,attempt) UNIQUE WHERE ((comparison_id IS NOT NULL) AND (ecosystem_suite_id IS NOT NULL))
#  index_executions_on_consumer_id_and_created_at   (consumer_id,created_at)
#  index_executions_on_ecosystem_suite_id           (ecosystem_suite_id)
#  index_executions_on_workflow_run_id              (workflow_run_id) UNIQUE WHERE (workflow_run_id IS NOT NULL)
#  index_executions_pending_on_created_at           (created_at) WHERE (status = 'pending'::execution_status)
#
# Foreign Keys
#
#  fk_rails_...  (comparison_id => comparisons.id) ON DELETE => cascade
#  fk_rails_...  (consumer_id => consumers.id) ON DELETE => nullify
#  fk_rails_...  (ecosystem_suite_id => ecosystem_suites.id) ON DELETE => nullify
#
