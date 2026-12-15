require "shellwords"

class Comparison::Investigation
  def initialize(comparison, visible)
    @comparison = comparison
    @visible = visible
    @producer = comparison.repository
    @producer_visible = visible.exists?(@producer.id)
  end

  def document
    entries = []
    counts = {}
    if @producer_visible && !@comparison.fork?
      entries = @comparison.executions.internal.where(consumer: Consumer.authorized.where(repository: @visible))
        .includes(consumer: :repository).order(:id).map { |execution| entry(execution) }
    end

    if @comparison.advisory? && @producer.github_visibility_matches?(fresh: true)
      advisory = Comparison::Advisory.new(@comparison, fresh: true)
      counts = advisory.private_counts if @producer_visible
      public_ids = advisory.public_results.map { it.execution.id }.to_set
      visible_ids = @visible.pluck(:id).to_set
      @comparison.executions.advisory.includes(consumer: [ :repository, :enrollment ]).order(:id).each do |execution|
        consumer = execution.consumer
        next unless consumer&.authorized?

        if visible_ids.include?(consumer.repository_id) && (public_ids.include?(execution.id) || consumer.repository.github_visibility_matches?(fresh: true))
          entries << entry(execution)
        elsif @producer_visible && public_ids.include?(execution.id)
          entries << entry(execution, public_only: true)
        end
      end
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

  def entry(execution, public_only: false)
    consumer = execution.consumer
    repo = consumer.repository.full_name
    current = consumer.enabled? && consumer.configuration_key == execution.configuration_key && consumer.command == execution.command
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
      inputs = nil
    else
      result.merge!(locked_version: execution.locked_version, reason: execution.reason,
        detail: execution.evidence["detail"], runner: execution.runner_version,
        environment: execution.evidence["environment"], seconds: execution.runner_seconds)
      missing << "environment" unless result[:environment]
    end
    if inputs || current
      result.merge!(framework: inputs ? inputs["framework"] : consumer.framework,
        lockfile: inputs ? inputs["lockfile"] : consumer.lockfile, command: Shellwords.split(execution.command))
      result[:package_inputs] = inputs.slice("ecosystem", "package", "manifest") if inputs
      result[:configuration] = inputs ? "recorded" : "matching_current"
      if !public_only && execution.regression? && !@comparison.superseded?
        result[:reproduce] = "commitkin investigate --run #{@comparison.id} --execution #{execution.id} --reproduce --json"
      end
    else
      missing << "configuration"
    end

    %w[base candidate].each do |side|
      result[side] = execution.attempts(side).map { |attempt| public_only ? attempt.slice("status") : attempt_details(attempt) }
      missing << side if result[side].empty?
    end
    result.compact.merge(missing:)
  end

  def attempt_details(attempt)
    fields = attempt.slice("status", "failure", "artifact", "installed", "dependencies")
    fields["selected_version"] = attempt["selected_version"] if attempt["selected_version"].is_a?(String)
    %w[tests assertions skipped].each do |key|
      count = attempt[key]
      fields[key] = count if count.is_a?(Integer) && count.between?(0, 2**31 - 1)
    end
    if attempt["locations"].is_a?(Array)
      fields["locations"] = attempt["locations"].grep(String).first(5)
    end
    fields
  end
end
