class RepositorySyncJob < ApplicationJob
  discard_on ActiveJob::DeserializationError
  retry_on Octokit::TooManyRequests, wait: :polynomially_longer

  def perform(installation)
    return if installation.suspended?
    installation.sync_repositories
  end
end
