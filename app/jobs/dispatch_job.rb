class DispatchJob < ApplicationJob
  retry_on Octokit::TooManyRequests, Octokit::ServerError, wait: :polynomially_longer
  def perform(execution)
    execution.dispatch!
  end
end
