class DispatchJob < ApplicationJob
  discard_on ActiveJob::DeserializationError
  retry_on Octokit::TooManyRequests, Octokit::ServerError, wait: :polynomially_longer
  def perform(execution)
    execution.dispatch!
  end
end
