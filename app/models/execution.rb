class Execution < ApplicationRecord
  WORKFLOW = "commitkin-compatibility.yml"
  belongs_to :consumer, optional: true
  belongs_to :compatibility_run, optional: true

  def available?
    status == "pending" && consumer && configuration_key == consumer.configuration_key &&
      consumer.authorized? && (!compatibility_run&.fork? || (compatibility_run.approved_at? && consumer.enrollment&.allow_forks?)) &&
      consumer.repository.github_installation.active? && !consumer.repository.archived? &&
      !consumer.library.repository.archived? && !%w[superseded conflict].include?(compatibility_run&.status)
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
      return unless status == "pending" && !workflow_run_id
      return finish!("incomplete", "coverage_changed") unless available? && repository_access?
      repo = consumer.repository
      repo.github_installation.with_rest_client do |api|
        revision = api.branch(repo.full_name, repo.default_branch).commit.sha
        response = api.post("repos/#{repo.full_name}/actions/workflows/#{WORKFLOW}/dispatches",
          ref: repo.default_branch, inputs: { execution: id },
          headers: { "X-GitHub-Api-Version" => "2026-03-10" })
        update!(workflow_run_id: Integer(response.workflow_run_id), consumer_sha: revision)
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
    { base: base, candidate: candidate, consumer: archive, gem: library.name, gemspec: library.gemspec_path,
      lockfile: consumer.lockfile, command: Shellwords.split(command), setup: compatibility_run_id.nil? }
  end

  def finish!(result, cause = nil, evidence: {}, require_access: false)
    with_consumer_lock do |owner|
      return unless status == "pending"
      if require_access && !(available? && repository_access?)
        result, cause, evidence = "incomplete", "coverage_changed", {}
      end
      update!(status: result, reason: cause, evidence: evidence, finished_at: Time.current, runner_seconds: evidence["seconds"])
      if compatibility_run
        PublishCheckJob.perform_later(compatibility_run)
      elsif owner && configuration_key == owner.configuration_key
        owner.update!(state: result == "pass" ? "enabled" : "setup_failed")
        owner.touch(:verified_at) if result == "pass"
      end
    end
  end

  def report!(payload)
    result, reason = CompatibilityEvidence.new(payload).verdict
    evidence = reason == "setup_error" ? {} : payload.slice("base", "candidate")
    seconds = payload["seconds"]
    evidence["seconds"] = seconds if seconds.is_a?(Integer) && seconds.between?(0, 3600)
    finish!(result, reason, evidence: evidence, require_access: true)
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
#  id                   :uuid             not null, primary key
#  base_sha             :string           not null
#  candidate_sha        :string           not null
#  command              :string           not null
#  configuration_key    :string           not null
#  consumer_sha         :string
#  evidence             :jsonb            not null
#  external             :boolean          default(FALSE), not null
#  finished_at          :datetime
#  locked_version       :string
#  reason               :string
#  runner_seconds       :integer
#  status               :string           default("pending"), not null
#  created_at           :datetime         not null
#  updated_at           :datetime         not null
#  compatibility_run_id :uuid
#  consumer_id          :uuid
#  workflow_run_id      :bigint
#
# Indexes
#
#  index_executions_on_compatibility_run_id                  (compatibility_run_id)
#  index_executions_on_compatibility_run_id_and_consumer_id  (compatibility_run_id,consumer_id) UNIQUE
#  index_executions_on_consumer_id                           (consumer_id)
#
# Foreign Keys
#
#  fk_rails_...  (compatibility_run_id => compatibility_runs.id)
#  fk_rails_...  (consumer_id => consumers.id) ON DELETE => nullify
#
