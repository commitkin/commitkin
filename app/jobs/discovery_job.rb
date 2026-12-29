class DiscoveryJob < ApplicationJob
  limits_concurrency key: ->(repository) { repository.id }, on_conflict: :discard
  discard_on Octokit::NotFound
  retry_on(*Octokit::RATE_LIMITED_ERRORS, Octokit::ServerError, Faraday::ConnectionFailed, Faraday::TimeoutError, wait: :polynomially_longer)

  def perform(repository)
    repository.scan_lockfiles
  end
end
