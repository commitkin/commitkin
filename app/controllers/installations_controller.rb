class InstallationsController < ApplicationController
  include CoverageAccess
  def index
    UserInstallationsSyncJob.perform_later(Current.user) unless Current.user.installations_synced_at&.after?(1.hour.ago)
    @connections = Current.user.user_github_installations.includes(github_installation: :account)
    repos = visible_repositories.includes(github_installation: :account).order(:name)
    @repositories = repos.group_by(&:github_installation_id)
    libraries = Library.where(repository: repos).includes(:repository).order(:name).to_a
    @libraries = libraries.group_by { |library| library.repository.github_installation_id }
    @consumers = Consumer.where(enrollment_id: nil, repository: repos, library: libraries).includes(:repository).order(:lockfile).group_by(&:library_id)
    owner_ids = @connections.select(&:admin?).map { |connection| connection.github_installation.account.github_id }
    @enrollments = Enrollment.for_repositories(repos, owner_ids: owner_ids).order(:created_at).load
    runs = CompatibilityRun.visible_to(repos).includes(:library).order(created_at: :desc).limit(20).to_a
    @run_outcomes = CompatibilityRun.dashboard_outcomes(runs, libraries)
    @setup = Execution.where(compatibility_run: nil, consumer: @consumers.values.flatten).order(created_at: :desc).group_by(&:consumer_id).transform_values(&:first)
  end
end
