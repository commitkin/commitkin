class ComparisonsController < ApplicationController
  PER_PAGE = 50

  def index
    @libraries = Library.where(repository: access.repositories).order(:name).to_a
    @library = @libraries.find { it.id == params[:library_id] } if params[:library_id]
    scope = Comparison.visible_to(access.repositories).includes(library: :repository)
    scope = scope.where(library: @library) if @library
    scope = scope.where(id: ...params[:before]) if params[:before]
    @comparisons = scope.order(id: :desc).limit(PER_PAGE + 1).to_a
    if @comparisons.size > PER_PAGE
      @comparisons.pop
      @older = @comparisons.last
    end
    internal = @comparisons.select { @libraries.include?(it.library) && !it.fork? }
    @verdicts = Comparison.verdicts(internal)
    @consumer_counts = Execution.where(comparison: @comparisons).group(:comparison_id).count
  end

  def show
    @comparison = Comparison.visible_to(access.repositories).includes(library: { repository: { github_installation: :account } }).find(params[:id])
    @producer_visible = access.repositories.exists?(@comparison.repository.id)
    output = Comparison::CheckOutput.new(@comparison)
    if @producer_visible && !@comparison.fork?
      @verdict = @comparison.verdict
      @summary = output.summary(@verdict)
    end
    @advisory_entries = output.advisory_entries if @comparison.advisory?
    @investigation = output if @verdict == "failure" || (@advisory_entries && output.advisory_regression?)
    @can_approve = @producer_visible && @comparison.awaiting_approval? && access.administrator?(@comparison.repository.github_installation)
    @can_retry = @producer_visible &&
      @comparison.executions.where.not(ecosystem_suite_id: nil).where(status: %w[regression baseline_failure flaky incomplete]).exists? &&
      access.administrator?(@comparison.repository.github_installation)
    consumer_executions = @comparison.executions.where(consumer: Consumer.where(repository: access.repositories))
      .includes(consumer: { repository: { github_installation: :account } }).order(:created_at).to_a
    suite_executions = @producer_visible ? @comparison.executions.where.not(ecosystem_suite_id: nil).includes(:ecosystem_suite).order(:created_at).to_a : []
    @executions = (consumer_executions + suite_executions).uniq(&:id)
    @recipes_by_consumer = SetupRecipe.latest_by_consumer_repo(
      @comparison.library.ecosystem,
      consumer_executions.map { it.consumer.repository.full_name }
    )
  end
end
