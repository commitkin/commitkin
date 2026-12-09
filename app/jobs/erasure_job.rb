class ErasureJob < ApplicationJob
  retry_on Erasure::RemotePending, Octokit::TooManyRequests, Octokit::ServerError, Faraday::ConnectionFailed,
    Faraday::TimeoutError, Faraday::ServerError, Faraday::TooManyRequestsError, wait: :polynomially_longer

  def perform(erasure)
    erasure.finish!
  end
end
