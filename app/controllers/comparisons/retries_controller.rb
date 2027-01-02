class Comparisons::RetriesController < ApplicationController
  def create
    comparison = Comparison.where(library: Library.where(repository: access.repositories))
      .preload(library: { repository: { github_installation: :account } })
      .find(params.expect(:comparison_id))
    access.require_admin!(comparison.repository.github_installation)

    execution_id = params.expect(:execution_id) if params.key?(:execution_id)
    retried = comparison.retry_failed!(execution_id:)
    return redirect_to comparison, alert: t(".unavailable") if retried.empty?

    redirect_to comparison, notice: t(".queued", count: retried.size)
  end
end
