class DiscoveryJob < ApplicationJob
  retry_on Octokit::TooManyRequests, wait: :polynomially_longer

  def perform(repository)
    repository.scan_lockfiles
  end
end
