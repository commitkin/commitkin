require "shellwords"

class Comparison::Investigation
  def initialize(comparison, visible)
    @comparison = comparison
    @visible = visible
    @producer = comparison.repository
    @producer_visible = visible.exists?(@producer.id)
  end

  def document
    entries = internal_entries
    counts = {}
    if @comparison.advisory? && @producer.github_visibility_matches?(fresh: true)
      advisory = Comparison::Advisory.new(@comparison, fresh: true)
      counts = advisory.private_counts if @producer_visible
      entries.concat(advisory_entries(advisory))
    end
    raise ActiveRecord::RecordNotFound unless @producer_visible || entries.any?

    pr = "https://github.com/#{@producer.full_name}/pull/#{@comparison.number}"
    {
      version: 1, run: @comparison.id, status: @comparison.status,
      url: Rails.configuration.x.compatibility_origin + Rails.application.routes.url_helpers.comparison_path(@comparison),
      producer: @producer.full_name, **@comparison.library.runner_package,
      pr:, base: @comparison.base_sha, head: @comparison.head_sha, candidate: @comparison.merge_sha,
      conclusion: (@comparison.verdict if @producer_visible && !@comparison.fork?),
      check: ("#{pr}/checks?check_run_id=#{@comparison.check_run_id}" if @comparison.check_run_id? && @producer_visible),
      advisory_check: ("#{pr}/checks?check_run_id=#{@comparison.advisory_check_run_id}" if @comparison.advisory_check_run_id?),
      private_counts: counts, consumers: entries
    }.compact
  end

  private

  def internal_entries
    return [] unless @producer_visible && !@comparison.fork?

    @comparison.executions.internal.where(consumer: Consumer.authorized.where(repository: @visible))
      .includes(consumer: { repository: { github_installation: :account } }).order(:id).map { |execution| entry(execution) }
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

  def entry(execution, public_only: false)
    consumer = execution.consumer
    repo = consumer.repository.full_name
    inputs = execution.evidence["inputs"]
    missing = []
    result = {
      execution: execution.id, repository: repo, revision: execution.consumer_sha, advisory: execution.advisory?,
      verdict: execution.status, log: ("https://github.com/#{repo}/actions/runs/#{execution.workflow_run_id}" if execution.workflow_run_id?)
    }
    missing << "revision" unless execution.consumer_sha?
    missing << "log" unless execution.workflow_run_id?
    if public_only
      missing << "restricted_diagnostics"
      inputs = nil unless consumer.enabled? && consumer.configuration_key == execution.configuration_key && consumer.command == execution.command
    else
      result.merge!(locked_version: execution.locked_version, reason: execution.reason,
        detail: execution.evidence["detail"], runner: execution.runner_version,
        environment: execution.evidence["environment"], retries: execution.evidence["retries"], seconds: execution.runner_seconds)
      missing << "environment" unless result[:environment]
    end
    if inputs
      result.merge!(framework: inputs["framework"], lockfile: inputs["lockfile"], command: Shellwords.split(execution.command))
      result[:package_inputs] = inputs.slice("ecosystem", "package", "manifest") unless public_only
      if !public_only && execution.regression? && !@comparison.superseded?
        result[:reproduce] = "commitkin investigate --run #{@comparison.id} --execution #{execution.id} --reproduce"
      end
    else
      missing << "configuration"
    end

    %w[base candidate].each do |side|
      attempts = execution.attempts(side)
      result[side] = public_only ? attempts.map { it.slice("status") } : attempts
      missing << side if attempts.empty?
    end
    result.compact.merge(missing:)
  end
end
