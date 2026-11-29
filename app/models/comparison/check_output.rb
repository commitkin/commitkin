# The text Commitkin publishes on GitHub Checks for a comparison.
class Comparison::CheckOutput
  Entry = Data.define(:text, :url)

  def initialize(comparison, fresh: false)
    @comparison = comparison
    @advisory = Comparison::Advisory.new(comparison, fresh:)
  end

  def summary(conclusion = @comparison.verdict)
    return I18n.t("checks.conflict") if @comparison.conflict?
    return I18n.t("checks.no_coverage") if conclusion == "neutral" && !@comparison.executions.internal.exists?

    I18n.t("checks.#{conclusion}")
  end

  def advisory_summary
    advisory_entries.map { |entry| entry.url ? "[#{entry.text}](#{entry.url})" : entry.text }.join("\n\n")
  end

  def advisory_entries
    return [ Entry.new(I18n.t("checks.#{@advisory.notice}"), nil) ] if @advisory.notice

    entries = @advisory.public_results.map { |result| public_entry(result) }
    entries += @advisory.private_counts.map do |status, count|
      Entry.new(I18n.t("checks.private_apps", count:, outcome: I18n.t("coverage_states.#{status}")), nil)
    end
    entries = [ Entry.new(I18n.t("checks.no_coverage"), nil) ] if entries.empty?
    entries.sort_by(&:text)
  end

  private

  def public_entry(result)
    repository, execution = result.repository, result.execution
    name = repository.full_name
    name += " (#{execution.consumer_sha.first(10)})" if execution.consumer_sha?
    outcomes = %w[base candidate].filter_map do |side|
      attempts = execution.attempts(side)
      next if attempts.empty?

      statuses = attempts.map { |attempt| I18n.t("test_outcomes.#{attempt.fetch('status')}") }.join(" → ")
      "#{I18n.t("checks.sides.#{side}")} #{statuses}"
    end
    url = "https://github.com/#{repository.full_name}/actions/runs/#{execution.workflow_run_id}" if execution.workflow_run_id?
    Entry.new([ name, I18n.t("coverage_states.#{execution.status}"), *outcomes ].join(" — "), url)
  end
end
