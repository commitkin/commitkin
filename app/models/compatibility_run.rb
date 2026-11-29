class CompatibilityRun < ApplicationRecord
  CHECK_NAME = "Commitkin / downstream compatibility"
  ADVISORY_NAME = "Commitkin / opted-in consumers"
  AdvisoryEntry = Data.define(:text, :workflow_path)
  belongs_to :library
  has_many :executions, dependent: :destroy
  delegate :repository, to: :library

  def self.visible_to(repositories)
    consumer_runs = Execution.where(external: true, consumer: Consumer.where(repository: repositories)).select(:compatibility_run_id)
    where(library: Library.where(repository: repositories)).or(where(id: consumer_runs))
  end

  def self.dashboard_outcomes(runs, libraries)
    library_ids = libraries.map(&:id).to_set
    internal = runs.select { |run| library_ids.include?(run.library_id) && !run.fork? }
    statuses = Execution.where(compatibility_run: internal, external: false).distinct.pluck(:compatibility_run_id, :status)
    statuses_by_run = statuses.group_by(&:first).transform_values { |rows| rows.map(&:last) }
    outcomes = internal.index_with { |run| run.verdict(statuses_by_run.fetch(run.id, [])) }
    runs.index_with { |run| outcomes.fetch(run, "advisory") }
  end

  def self.refresh(library, number, approval: nil)
    repo = library.repository
    return if repo.archived? || repo.github_installation.suspended?
    library.with_lock do
      repo.github_installation.with_rest_client do |api|
        pr = api.pull_request(repo.full_name, number)
        fork = pr.head.repo && pr.head.repo.id != repo.github_id
        eligible = pr.state == "open" && !pr.draft && pr.head.repo &&
          pr.base.ref == repo.default_branch && pr.base.repo.id == repo.github_id
        consumers = library.consumers.enabled.includes(:repository, :enrollment).select(&:authorized?)
        consumers.select! { |consumer| consumer.enrollment&.allow_forks? } if fork
        eligible &&= consumers.any? if fork
        runs = library.compatibility_runs.where(number: number)
        current = runs.find_by(base_sha: pr.base.sha, head_sha: pr.head.sha) if eligible
        runs.where.not(status: "superseded").each { |run| run.supersede! unless run == current }
        return unless eligible
        approving = fork && approval && current && approval.id == current.id && !current.approved_at?
        return if current&.status == "pending" && !approving

        merge = pr.merge_commit_sha if pr.mergeable
        if merge
          parents = api.commit(repo.full_name, merge).parents.map(&:sha)
          merge = nil unless parents == [ pr.base.sha, pr.head.sha ]
        end
        run = current || runs.build(base_sha: pr.base.sha, head_sha: pr.head.sha)
        run.executions.delete_all if run.status == "superseded"
        run.advisory_check_id = nil if fork && run.merge_sha != merge
        run.approved_at = Time.current if approving && merge
        run.update!(merge_sha: merge, fork: !!fork, status: merge ? "pending" : "conflict")
        if merge && (!fork || run.approved_at?)
          consumers.each do |consumer|
            execution = run.executions.find_or_initialize_by(consumer: consumer)
            next if execution.persisted?
            execution.update!(configuration_key: consumer.configuration_key, external: consumer.enrollment_id?,
              base_sha: run.base_sha, candidate_sha: merge, locked_version: consumer.version, command: consumer.command)
            DispatchJob.perform_later(execution)
          end
        end
        PublishCheckJob.perform_later(run)
        if !merge && pr.mergeable != false && run.created_at > 3.minutes.ago
          PullRequestCheckJob.set(wait: 15.seconds).perform_later(library, number)
        end
      end
    end
  end

  def supersede!
    update!(status: "superseded", approved_at: nil)
    executions.where(status: "pending").find_each { |execution| execution.finish!("incomplete", "superseded") }
    PublishCheckJob.perform_later(self)
  end

  def verdict(results = nil)
    return "cancelled" if status == "superseded"
    return "neutral" if status == "conflict"
    results ||= executions.where(external: false).pluck(:status)
    return "in_progress" if results.include?("pending")
    return "failure" if results.include?("regression")
    results.present? && results.all?("pass") ? "success" : "neutral"
  end

  def summary(conclusion = verdict)
    return I18n.t("checks.conflict") if status == "conflict"
    return I18n.t("checks.no_coverage") if conclusion == "neutral" && !executions.where(external: false).exists?
    I18n.t("checks.#{conclusion}")
  end

  def advisory?
    !repository.private? && (fork? || advisory_check_id? || executions.where(external: true).exists?)
  end

  def advisory_summary
    advisory_entries(fresh: true).map { |entry| entry.workflow_path ? "[#{entry.text}](https://github.com/#{entry.workflow_path})" : entry.text }.join("\n\n")
  end

  def advisory_entries(fresh: false)
    notice = case status
    when "superseded" then "cancelled"
    when "conflict" then "conflict"
    else "approval" if fork? && !approved_at?
    end
    return [ AdvisoryEntry.new(I18n.t("checks.#{notice}"), nil) ] if notice

    entries = []
    private_counts = Hash.new(0)
    executions.where(external: true).includes(consumer: [ :enrollment, :repository ]).each do |execution|
      consumer = execution.consumer
      next unless consumer&.authorized?
      label = I18n.t("coverage_states.#{execution.status}")
      if consumer.enrollment.consented_private?
        private_counts[label] += 1
      else
        repo = consumer.repository
        next unless repo.github_visibility_matches?(fresh:)
        name = repo.full_name
        name += " (#{execution.consumer_sha.first(10)})" if execution.consumer_sha?
        path = "#{repo.full_name}/actions/runs/#{execution.workflow_run_id}" if execution.workflow_run_id?
        outcomes = %w[base candidate].filter_map do |side|
          attempts = execution.evidence[side]
          next if attempts.blank?
          statuses = attempts.map { |attempt| I18n.t("test_outcomes.#{attempt.fetch('status')}") }.join(" → ")
          "#{I18n.t("compatibility_runs.show.#{side}")} #{statuses}"
        end
        entries << AdvisoryEntry.new([ name, label, *outcomes ].join(" — "), path)
      end
    end
    private_counts.each { |label, count| entries << AdvisoryEntry.new(I18n.t("checks.private_apps", count: count, outcome: label), nil) }
    entries << AdvisoryEntry.new(I18n.t("checks.no_coverage"), nil) if entries.empty?
    entries.sort_by(&:text)
  end

  def publish!
    with_lock do
      return if repository.github_installation.suspended?
      repository.github_installation.with_rest_client do |api|
        unless fork?
          conclusion = verdict
          publish_check(api, CHECK_NAME, :check_id, conclusion, summary(conclusion))
        end
        if advisory?
          pending = executions.where(external: true, status: "pending").exists?
          publish_check(api, ADVISORY_NAME, :advisory_check_id, pending ? "in_progress" : "neutral", advisory_summary)
        end
      end
    end
  end

  private

  def publish_check(api, name, column, conclusion, description)
    options = { external_id: id, details_url: Rails.configuration.x.compatibility_origin + Rails.application.routes.url_helpers.compatibility_run_path(self),
      output: { title: name, summary: description } }
    if conclusion == "in_progress"
      options[:status] = "in_progress"
    else
      options.merge!(status: "completed", conclusion: conclusion)
    end
    # A fork's test merge belongs to the producer repository where the App is installed.
    revision = fork? ? merge_sha : head_sha
    return unless revision
    remote_id = self[column] || api.check_runs_for_ref(repository.full_name, revision, check_name: name, filter: "all").check_runs.find { |r| r.external_id == id && r.app.id == Rails.configuration.x.github_app.id }&.id
    return if status == "superseded" && !remote_id
    if remote_id
      api.update_check_run(repository.full_name, remote_id, options)
    else
      update!(column => api.create_check_run(repository.full_name, name, revision, options).id)
    end
  end
end

# == Schema Information
#
# Table name: compatibility_runs
# Database name: primary
#
#  id                :uuid             not null, primary key
#  approved_at       :datetime
#  base_sha          :string           not null
#  fork              :boolean          default(FALSE), not null
#  head_sha          :string           not null
#  merge_sha         :string
#  number            :integer          not null
#  status            :string           default("pending"), not null
#  created_at        :datetime         not null
#  updated_at        :datetime         not null
#  advisory_check_id :bigint
#  check_id          :bigint
#  library_id        :uuid             not null
#
# Indexes
#
#  idx_on_library_id_number_base_sha_head_sha_671e616246  (library_id,number,base_sha,head_sha) UNIQUE
#  index_compatibility_runs_on_library_id                 (library_id)
#
# Foreign Keys
#
#  fk_rails_...  (library_id => libraries.id)
#
