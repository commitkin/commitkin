class InstallationsController < ApplicationController
  include CoverageAccess
  def index
    UserInstallationsSyncJob.perform_later(Current.user) unless Current.user.installations_synced_at&.after?(1.hour.ago)
    @connections = Current.user.user_github_installations.includes(github_installation: :account)
    repos = visible_repositories.includes(github_installation: :account).order(:name)
    @repositories = repos.group_by(&:github_installation_id)
    @libraries = Library.where(repository: repos).includes(:repository).order(:name).group_by { |lib| lib.repository.github_installation_id }
    @consumers = Consumer.where(repository: repos, library: @libraries.values.flatten).includes(:repository).order(:lockfile).group_by(&:library_id)
    @runs = CompatibilityRun.where(library: @libraries.values.flatten).includes(:library).order(created_at: :desc).limit(20)
    @setup = Execution.where(compatibility_run: nil, consumer: @consumers.values.flatten).order(created_at: :desc).group_by(&:consumer_id).transform_values(&:first)
  end
end
