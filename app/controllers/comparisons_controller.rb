class ComparisonsController < ApplicationController
  def show
    @comparison = Comparison.visible_to(visible_repositories).find(params[:id])
    producer_visible = visible_repositories.exists?(@comparison.repository.id)
    output = Comparison::CheckOutput.new(@comparison)
    @summary = output.summary if producer_visible && !@comparison.fork?
    @advisory_entries = output.advisory_entries if @comparison.advisory?
    @can_approve = producer_visible && @comparison.awaiting_approval? && access.administrator?(@comparison.repository.github_installation)
    @executions = @comparison.executions.joins(:consumer).where(consumers: { repository_id: visible_repositories.select(:id) })
      .includes(consumer: { repository: { github_installation: :account } }).order(:created_at)
  end

  def approve
    comparison = Comparison.where(library: Library.where(repository: visible_repositories)).find(params[:id])
    access.require_admin!(comparison.repository.github_installation)
    comparison.approve_fork!(Current.user)
    redirect_to comparison
  end
end
