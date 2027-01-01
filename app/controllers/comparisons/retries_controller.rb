class Comparisons::RetriesController < ApplicationController
  def create
    comparison = Comparison.where(library: Library.where(repository: access.repositories))
      .preload(library: { repository: { github_installation: :account } })
      .find(params.expect(:comparison_id))
    access.require_admin!(comparison.repository.github_installation)

    retried = if params[:execution_id].present?
      [ comparison.executions.find(params.expect(:execution_id)).retry! ]
    else
      comparison.retry_failed!
    end
    redirect_to comparison, notice: t(".queued", count: retried.size)
  end
end
