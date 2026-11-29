class InstallationsController < ApplicationController
  def index
    @installations = access.installations.includes(:account).order(:created_at).to_a
    @administered = @installations.select { access.administrator?(it) }
    repos = visible_repositories.includes(github_installation: :account).order(:name)
    @repositories = repos.group_by(&:github_installation_id)
    libraries = Library.where(repository: repos).includes(:repository).order(:name).to_a
    @libraries = libraries.group_by { |library| library.repository.github_installation_id }
    @consumers = Consumer.where(enrollment_id: nil, repository: repos, library: libraries).includes(:repository).order(:lockfile).group_by(&:library_id)
    @enrollments = Enrollment.for_repositories(repos, owner_account_ids: @administered.map(&:account_id)).preload(:producer_account, producer: { github_installation: :account }).order(:created_at).load
    comparisons = Comparison.visible_to(repos).includes(:library).order(created_at: :desc).limit(20).to_a
    verdicts = Comparison.verdicts(comparisons.select { libraries.include?(it.library) && !it.fork? })
    @comparison_outcomes = comparisons.index_with { verdicts.fetch(it, "advisory") }
    @setup = Execution.verification.where(consumer: @consumers.values.flatten).order(created_at: :desc).group_by(&:consumer_id).transform_values(&:first)
  end
end
