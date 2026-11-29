class PublishCheckJob < ApplicationJob
  discard_on Octokit::NotFound
  retry_on Octokit::TooManyRequests, Octokit::ServerError, wait: :polynomially_longer
  def perform(comparison)
    comparison.publish!
  end
end
