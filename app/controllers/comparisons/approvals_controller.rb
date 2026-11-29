class Comparisons::ApprovalsController < ApplicationController
  # Approves the exact base and head revision shown; a newer push needs a new approval.
  def create
    comparison = Comparison.where(library: Library.where(repository: visible_repositories)).find(params[:comparison_id])
    access.require_admin!(comparison.repository.github_installation)
    comparison.approve_fork!(Current.user)
    redirect_to comparison, notice: t(".approved")
  end
end
