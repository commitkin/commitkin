class PullRequestCheckJob < ApplicationJob
  discard_on ActiveJob::DeserializationError, Octokit::NotFound
  retry_on Octokit::TooManyRequests, Octokit::ServerError, wait: :polynomially_longer
  def perform(library, number)
    CompatibilityRun.refresh(library, number)
  end
end
