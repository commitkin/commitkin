class ComparisonsController < ApplicationController
  PER_PAGE = 50

  def index
    @libraries = Library.where(repository: visible_repositories).order(:name).to_a
    @library = @libraries.find { it.id == params[:library_id] } if params[:library_id]
    scope = Comparison.visible_to(visible_repositories).includes(library: :repository)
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
    @comparison = Comparison.visible_to(visible_repositories).includes(library: { repository: { github_installation: :account } }).find(params[:id])
    @producer_visible = visible_repositories.exists?(@comparison.repository.id)
    output = Comparison::CheckOutput.new(@comparison)
    if @producer_visible && !@comparison.fork?
      @verdict = @comparison.verdict
      @summary = output.summary(@verdict)
    end
    @advisory_entries = output.advisory_entries if @comparison.advisory?
    @can_approve = @producer_visible && @comparison.awaiting_approval? && access.administrator?(@comparison.repository.github_installation)
    @executions = @comparison.executions.joins(:consumer).where(consumers: { repository_id: visible_repositories.select(:id) })
      .includes(consumer: { repository: { github_installation: :account } }).order(:created_at)
  end
end
