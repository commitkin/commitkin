class RepositorySyncJob < ApplicationJob
  retry_on Octokit::TooManyRequests, wait: :polynomially_longer

  def perform(installation)
    installation.sync_repositories
  end
end
