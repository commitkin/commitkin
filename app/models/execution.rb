require "shellwords"

class Execution < ApplicationRecord
  WORKFLOW = "commitkin-compatibility.yml"
  # Causes the runner reports with a failed run. Anything else is recorded as runner_error.
  RUNNER_ERRORS = %w[image_unavailable prepare_failed build_failed setup_failed package_unverified unrecognized_output
    output_limit test_timeout archive_unavailable invalid_settings invalid_inputs database_unavailable timed_out runner_error]
  belongs_to :consumer, optional: true
  belongs_to :comparison, optional: true

  enum :kind, %w[verification comparison].index_by(&:itself), validate: true
  enum :status, %w[pending pass regression baseline_failure flaky incomplete].index_by(&:itself), validate: true

  after_update_commit -> { comparison.broadcast_refresh_later }, if: :comparison

  scope :internal, -> { where(advisory: false) }
  scope :advisory, -> { where(advisory: true) }

  def self.erase_consumer_details!(records)
    records.verification.delete_all
    history = records.comparison
    history.pending.update_all(status: "incomplete", reason: "coverage_changed", finished_at: Time.current)
    history.update_all(command: "", locked_version: "", consumer_sha: nil, workflow_run_id: nil,
      runner_version: nil, runner_seconds: nil, evidence: {}, configuration_key: Arel.sql("gen_random_uuid()"))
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

  def failures(side)
    attempts(side).pluck("failure").compact.uniq
  end

  def available?
    pending? && consumer && configuration_key == consumer.configuration_key &&
      consumer.authorized? && (!comparison&.fork? || (comparison.fork_approved_at? && consumer.enrollment&.allow_forks?)) &&
      consumer.repository.github_installation.active? && !consumer.repository.archived? &&
      !consumer.library.repository.archived? && !(comparison&.superseded? || comparison&.conflict?)
  end

  def with_authenticated_workflow(claims)
    with_consumer_lock do |owner|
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
    with_consumer_lock do
      return unless pending? && !workflow_run_id
      return finish!("incomplete", "coverage_changed") unless available? && repository_access?
      repo = consumer.repository
      repo.github_installation.with_rest_client do |api|
        revision = api.branch(repo.full_name, repo.default_branch).commit.sha
        response = api.post("repos/#{repo.full_name}/actions/workflows/#{WORKFLOW}/dispatches",
          ref: repo.default_branch, inputs: { execution: id },
          headers: { "X-GitHub-Api-Version" => "2026-03-10" })
        update!(workflow_run_id: Integer(response.workflow_run_id), consumer_sha: revision, dispatched_at: Time.current)
      end
    end
  rescue Octokit::NotFound, Octokit::Forbidden, Octokit::UnprocessableEntity => error
    raise if error.is_a?(Octokit::TooManyRequests)
    finish!("incomplete", "workflow_unavailable")
  end

  def inputs
    repo = consumer.repository
    library = consumer.library
    base, candidate = library.repository.github_installation.with_rest_client do |api|
      [ base_sha, candidate_sha ].map { |sha| api.archive_link(library.repository.full_name, ref: sha) }
    end
    archive = repo.github_installation.with_rest_client { |api| api.archive_link(repo.full_name, ref: consumer_sha) }
    { **library.runner_package, base:, candidate:, consumer: archive, framework: consumer.framework,
      lockfile: consumer.lockfile, command: Shellwords.split(command), setup: verification? }
  end

  def finish!(result, cause = nil, evidence: {}, require_access: false)
    with_consumer_lock do |owner|
      return unless pending?
      if require_access && !(available? && repository_access?)
        result, cause, evidence = "incomplete", "coverage_changed", {}
      elsif require_access && comparison
        evidence["inputs"] = owner.library.runner_package.merge(framework: owner.framework, lockfile: owner.lockfile)
      end
      update!(status: result, reason: cause, evidence: evidence, finished_at: Time.current, runner_seconds: evidence["seconds"])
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
    if (code = payload["error"]).present?
      result, reason = "incomplete", RUNNER_ERRORS.include?(code) ? code : "runner_error"
      evidence = { "detail" => payload["detail"].to_s.first(1024).presence }.compact
    else
      report = CompatibilityEvidence.new(payload)
      result, reason = report.verdict
      evidence = report.attempts.dup
    end
    if (environment = payload["environment"]).is_a?(Hash)
      settings = environment.slice("image", "postgres", "platform", "prepared_platform", "postgres_platform").select do |_, value|
        value.is_a?(String) && value.present? && value.bytesize <= 128
      end
      %w[image_config prepared_image prepared_config prepared_files_v1 prepared_runtime_v1 postgres_config].each do |key|
        value = environment[key]
        settings[key] = value if value.is_a?(String) && value.match?(/\Asha256:[0-9a-f]{64}\z/)
      end
      evidence["environment"] = settings if settings.any?
    end
    seconds = payload["seconds"]
    evidence["seconds"] = seconds if seconds.is_a?(Integer) && seconds.between?(0, 7200)
    finish!(result, reason, evidence:, require_access: true)
  end

  private

  # Verification and revocation lock the consumer before its execution.
  def with_consumer_lock
    transaction do
      owner = Consumer.lock.find_by(id: consumer_id)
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
#  id                :uuid             not null, primary key
#  advisory          :boolean          default(FALSE), not null
#  base_sha          :string           not null
#  candidate_sha     :string           not null
#  command           :string           not null
#  configuration_key :uuid             not null
#  consumer_sha      :string
#  dispatched_at     :datetime
#  evidence          :jsonb            not null
#  finished_at       :datetime
#  heartbeat_at      :datetime
#  kind              :enum             not null
#  locked_version    :string           not null
#  reason            :string
#  runner_seconds    :integer
#  runner_version    :string
#  started_at        :datetime
#  status            :enum             default("pending"), not null
#  created_at        :datetime         not null
#  updated_at        :datetime         not null
#  comparison_id     :uuid
#  consumer_id       :uuid
#  workflow_run_id   :bigint
#
# Indexes
#
#  index_executions_on_comparison_id_and_consumer_id  (comparison_id,consumer_id) UNIQUE WHERE (comparison_id IS NOT NULL)
#  index_executions_on_consumer_id_and_created_at     (consumer_id,created_at)
#  index_executions_on_workflow_run_id                (workflow_run_id) UNIQUE WHERE (workflow_run_id IS NOT NULL)
#  index_executions_pending_on_created_at             (created_at) WHERE (status = 'pending'::execution_status)
#
# Foreign Keys
#
#  fk_rails_...  (comparison_id => comparisons.id) ON DELETE => cascade
#  fk_rails_...  (consumer_id => consumers.id) ON DELETE => nullify
#
