class PublishCheckJob < ApplicationJob
  discard_on Octokit::NotFound
  retry_on(*Octokit::RATE_LIMITED_ERRORS, Octokit::ServerError, Faraday::ConnectionFailed, Faraday::TimeoutError, wait: :polynomially_longer)
  def perform(comparison)
    comparison.publish!
  end
end
