class DiscoveryJob < ApplicationJob
  discard_on ActiveJob::DeserializationError
  retry_on Octokit::TooManyRequests, wait: :polynomially_longer

  def perform(repository)
    repository.scan_lockfiles
  end
end
