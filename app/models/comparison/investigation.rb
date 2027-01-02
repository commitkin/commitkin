require "shellwords"

class Comparison::Investigation
  # Keep failure output, retries and environment details out of summary queries.
  SUMMARY_EVIDENCE = <<~SQL
    jsonb_build_object(
      'inputs', evidence -> 'inputs',
      'environment', jsonb_typeof(evidence -> 'environment') = 'object',
      'base', jsonb_path_query_array(evidence, '$.base[*].status'),
      'candidate', jsonb_path_query_array(evidence, '$.candidate[*].status')
    ) AS summary_evidence
  SQL

  def self.lookup(visible, run: nil, producer: nil, **revision)
    comparisons = Comparison.visible_to(visible).preload(library: { repository: { github_installation: :account } })
    comparison = run ? comparisons.find(run) : comparisons.current_for(producer).find_sole_by(revision)
    new(comparison, visible)
  end

  def initialize(comparison, visible)
    @comparison = comparison
    @visible = visible
    @producer = comparison.repository
    @producer_visible = visible.exists?(@producer.id)
  end

  def document
    entries = internal_entries
    counts = {}
    if advisory_visible?
      advisory = Comparison::Advisory.new(@comparison, fresh: true)
      counts = advisory.private_counts if @producer_visible
      entries.concat(advisory_entries(advisory))
    end
    raise ActiveRecord::RecordNotFound unless @producer_visible || entries.any?

    metadata(counts).merge(version: 1, consumers: entries)
  end

  def summary_page(page:, per_page:)
    candidates = internal_visible? ? visible_executions.latest_attempts.internal : @comparison.executions.none
    counts = {}
    if advisory_visible?
      enrolled = Consumer.authorized.where.not(enrollment_id: nil)
      apps = enrolled.where(repository: @visible)
      if @producer_visible
        private_apps = enrolled.where(repository: Repository.where(private: true))
        counts = @comparison.executions.advisory.where(consumer: private_apps).group(:status).count
        apps = apps.or(enrolled.where(repository: Repository.where(private: false)))
      end
      candidates = candidates.or(@comparison.executions.advisory.where(consumer: apps))
    end

    total = candidates.count
    # Page IDs before projecting JSON or contacting GitHub. Rejected rows leave gaps
    # so a later page never needs to recheck earlier pages to find its offset.
    ids = candidates.order(:advisory, :id).offset((page - 1) * per_page).limit(per_page).select(:id)
    results = summary_entries(ids)
    raise ActiveRecord::RecordNotFound unless @producer_visible || results.any?

    metadata(counts).except(:manifest).merge(total:, page:, next_page: (page + 1 if total > page * per_page), results:)
  end

  def diagnostic_entry(id)
    execution = visible_executions.find(id)
    if execution.advisory?
      consumer = execution.consumer
      raise ActiveRecord::RecordNotFound unless consumer.authorized? && advisory_visible?
      raise ActiveRecord::RecordNotFound unless consumer.repository.github_visibility_matches?(fresh: true)
    elsif !internal_visible?
      raise ActiveRecord::RecordNotFound
    end

    {
      execution: execution.id, verdict: execution.status, reason: execution.reason,
      missing: missing_evidence(execution, execution.evidence, inputs: execution.evidence["inputs"]),
      base: execution.failures("base").join("\n"), candidate: execution.failures("candidate").join("\n"),
      setup: execution.evidence["detail"]
    }.compact
  end

  private

  def metadata(counts)
    pr = "https://github.com/#{@producer.full_name}/pull/#{@comparison.number}" if @comparison.number
    {
      run: @comparison.id, status: @comparison.status,
      url: Rails.configuration.x.compatibility_origin + Rails.application.routes.url_helpers.comparison_path(@comparison),
      producer: @producer.full_name, **@comparison.library.runner_package,
      pr:, base: @comparison.base_sha, head: @comparison.head_sha, candidate: @comparison.merge_sha,
      conclusion: (@comparison.verdict if internal_visible?),
      check: ("#{pr}/checks?check_run_id=#{@comparison.check_run_id}" if pr && @comparison.check_run_id? && @producer_visible),
      advisory_check: ("#{pr}/checks?check_run_id=#{@comparison.advisory_check_run_id}" if @comparison.advisory_check_run_id?),
      private_counts: counts
    }.compact
  end

  def internal_visible?
    @producer_visible && !@comparison.fork?
  end

  def advisory_visible?
    @comparison.advisory? && @producer.github_visibility_matches?(fresh: true)
  end

  def visible_executions
    rows = @comparison.executions.where(consumer: Consumer.authorized.where(repository: @visible))
    rows = rows.or(@comparison.executions.where(ecosystem_suite: @comparison.library.ecosystem_suites)) if internal_visible?
    rows.preload(:ecosystem_suite, consumer: { repository: { github_installation: :account } })
  end

  def internal_entries
    return [] unless internal_visible?

    visible_executions.latest_attempts.internal.order(:id).map { |execution| entry(execution) }
  end

  def advisory_entries(advisory)
    public_ids = advisory.public_results.map { it.execution.id }.to_set
    visible_ids = @visible.ids.to_set
    advisory.executions.order(:id).filter_map do |execution|
      consumer = execution.consumer
      next unless consumer&.authorized?

      disclosed = public_ids.include?(execution.id)
      if visible_ids.include?(consumer.repository_id) && (disclosed || consumer.repository.github_visibility_matches?(fresh: true))
        entry(execution)
      elsif @producer_visible && disclosed
        entry(execution, public_only: true)
      end
    end
  end

  def summary_entries(ids)
    rows = @comparison.executions.where(id: ids).order(:advisory, :id)
      .select(:id, :ecosystem_suite_id, :consumer_id, :advisory, :consumer_sha, :workflow_run_id, :status, :reason, :configuration_key, :command, SUMMARY_EVIDENCE)
      .preload(:ecosystem_suite, consumer: { repository: { github_installation: :account } }).to_a
    app_ids = rows.select(&:advisory?).map { it.consumer.repository_id }
    visible_ids = @visible.where(id: app_ids).ids.to_set
    rows.filter_map do |execution|
      next entry(execution, summary: true) if execution.ecosystem_suite
      app = execution.consumer.repository
      public_only = execution.advisory? && !visible_ids.include?(app.id)
      next if public_only && (!@producer_visible || app.private?)
      next if execution.advisory? && !app.github_visibility_matches?(fresh: true)

      entry(execution, public_only:, summary: true)
    end
  end

  def entry(execution, public_only: false, summary: false)
    if (suite = execution.ecosystem_suite)
      evidence = summary ? execution.summary_evidence : execution.evidence
      return {
        execution: execution.id, suite: suite.name, repository: evidence.dig("inputs", "repository") || suite.repository_full_name,
        revision: evidence.dig("inputs", "revision"), verdict: execution.status, reason: execution.reason,
        base: evidence["base"], candidate: evidence["candidate"], advisory: false, detail: evidence["detail"],
        log: ("https://github.com/#{@producer.full_name}/actions/runs/#{execution.workflow_run_id}" if execution.workflow_run_id?)
      }.compact
    end

    consumer = execution.consumer
    repo = consumer.repository.full_name
    evidence = summary ? execution.summary_evidence : execution.evidence
    inputs = evidence["inputs"]
    result = {
      execution: execution.id, repository: repo, revision: execution.consumer_sha, advisory: execution.advisory?,
      verdict: execution.status, log: ("https://github.com/#{repo}/actions/runs/#{execution.workflow_run_id}" if execution.workflow_run_id?)
    }
    if public_only
      inputs = nil unless consumer.enabled? && consumer.configuration_key == execution.configuration_key && consumer.command == execution.command
    else
      result[:reason] = execution.reason
    end
    result.merge!(framework: inputs["framework"], lockfile: inputs["lockfile"]) if inputs
    result[:missing] = missing_evidence(execution, evidence, inputs:, public_only:)
    base = evidence.fetch("base", [])
    candidate = evidence.fetch("candidate", [])
    return result.compact.merge(base:, candidate:) if summary

    result["base"] = public_only ? base.map { it.slice("status") } : base
    result["candidate"] = public_only ? candidate.map { it.slice("status") } : candidate
    result[:command] = Shellwords.split(execution.command) if inputs
    unless public_only
      result.merge!(locked_version: execution.locked_version, detail: evidence["detail"], runner: execution.runner_version,
        environment: evidence["environment"], retries: evidence["retries"], static_risk: evidence["static_risk"],
        seconds: execution.runner_seconds)
      result[:package_inputs] = inputs.slice("ecosystem", "package", "manifest") if inputs
      if inputs && execution.regression? && !@comparison.superseded?
        result[:reproduce] = "commitkin investigate --run #{@comparison.id} --execution #{execution.id} --reproduce"
      end
    end
    result.compact
  end

  def missing_evidence(execution, evidence, inputs:, public_only: false)
    missing = []
    missing << "revision" unless execution.consumer_sha?
    missing << "log" unless execution.workflow_run_id?
    if public_only
      missing << "restricted_diagnostics"
    elsif !evidence["environment"]
      missing << "environment"
    end
    missing << "configuration" unless inputs
    missing << "base" if evidence.fetch("base", []).empty?
    missing << "candidate" if evidence.fetch("candidate", []).empty?
    missing
  end
end
