class CompatibilityRunsController < ApplicationController
  include CoverageAccess
  def show
    @run = CompatibilityRun.where(library: Library.where(repository: visible_repositories)).find(params[:id])
    @executions = @run.executions.joins(:consumer).where(consumers: { repository_id: visible_repositories.select(:id) }).includes(consumer: { repository: { github_installation: :account } }).order(:created_at)
  end
end
