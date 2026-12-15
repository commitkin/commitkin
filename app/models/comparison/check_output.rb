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

    case conclusion
    when "success" then with_untested(I18n.t("checks.success", count: @comparison.executions.internal.count))
    when "neutral" then with_untested(I18n.t("checks.neutral"))
    else I18n.t("checks.#{conclusion}")
    end
  end

  def github_summary(conclusion = @comparison.verdict)
    text = summary(conclusion)
    conclusion == "failure" ? with_investigation(text) : text
  end

  def advisory_summary
    text = advisory_entries.map { |entry| entry.url ? "[#{entry.text}](#{entry.url})" : entry.text }.join("\n\n")
    advisory_regression? ? with_investigation(text) : text
  end

  def advisory_regression?
    !@advisory.notice && (@advisory.public_results.any? { it.execution.regression? } || @advisory.private_counts["regression"].positive?)
  end

  def command
    "commitkin investigate --run #{@comparison.id}"
  end

  def prompt
    I18n.t("checks.investigate.prompt", command:)
  end

  def advisory_entries
    return [ Entry.new(I18n.t("checks.#{@advisory.notice}"), nil) ] if @advisory.notice

    entries = @advisory.public_results.map { |result| public_entry(result) }
    entries += @advisory.private_counts.map do |status, count|
      Entry.new(I18n.t("checks.private_apps", count:, outcome: I18n.t("coverage_states.#{status}")), nil)
    end
    return [ Entry.new(I18n.t("checks.no_coverage"), nil) ] if entries.empty?

    entries.sort_by(&:text) << Entry.new(I18n.t("checks.advisory_scope"), nil)
  end

  private

  def with_investigation(text)
    cli = Rails.configuration.x.compatibility_origin + Rails.application.routes.url_helpers.cli_path
    [ text, I18n.t("checks.investigate.guide", cli:), "```sh\n#{command}\n```", "```text\n#{prompt}\n```" ].join("\n\n")
  end

  # Counts only: the producer's PR may be public while the untested apps are private.
  def with_untested(summary)
    untested = @comparison.library.consumers.authorized.where(enrollment_id: nil).where.not(state: :enabled).count
    untested.zero? ? summary : "#{summary} #{I18n.t("checks.untested", count: untested)}"
  end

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
