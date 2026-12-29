class ErasureJob < ApplicationJob
  limits_concurrency key: ->(erasure) { erasure.id }
  retry_on Erasure::RemotePending, *Octokit::RATE_LIMITED_ERRORS, Octokit::ServerError, Faraday::ConnectionFailed,
    Faraday::TimeoutError, Faraday::ServerError, Faraday::TooManyRequestsError, wait: :polynomially_longer

  def perform(erasure)
    erasure.finish!
  end
end
