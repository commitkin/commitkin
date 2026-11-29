class CompatibilityRunsController < ApplicationController
  def show
    @run = CompatibilityRun.visible_to(visible_repositories).find(params[:id])
    @producer_visible = visible_repositories.exists?(@run.repository.id)
    @summary = @run.summary if @producer_visible && !@run.fork?
    @advisory = @run.advisory_entries if @run.advisory?
    @can_approve = @producer_visible && @run.fork? && !@run.approved_at? && @run.status == "pending" && access.administrator?(@run.repository.github_installation)
    @executions = @run.executions.joins(:consumer).where(consumers: { repository_id: visible_repositories.select(:id) })
      .includes(consumer: { repository: { github_installation: :account } }).order(:created_at)
  end

  def approve
    run = CompatibilityRun.where(library: Library.where(repository: visible_repositories)).find(params[:id])
    access.require_admin!(run.repository.github_installation)
    CompatibilityRun.refresh(run.library, run.number, approval: run)
    redirect_to compatibility_run_path(run)
  end
end
