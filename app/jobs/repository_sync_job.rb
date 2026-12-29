class RepositorySyncJob < ApplicationJob
  limits_concurrency key: ->(installation) { installation.id }, on_conflict: :discard
  retry_on(*Octokit::RATE_LIMITED_ERRORS, Octokit::ServerError, Faraday::ConnectionFailed, Faraday::TimeoutError, wait: :polynomially_longer)

  def perform(installation)
    installation.sync_repositories
  end
end
