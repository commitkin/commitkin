class DispatchJob < ApplicationJob
  retry_on(*Octokit::RATE_LIMITED_ERRORS, Octokit::ServerError, Faraday::ConnectionFailed, Faraday::TimeoutError, wait: :polynomially_longer)
  def perform(execution)
    execution.dispatch!
  end
end
