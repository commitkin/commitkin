class PublishCheckJob < ApplicationJob
  discard_on ActiveJob::DeserializationError, Octokit::NotFound
  retry_on Octokit::TooManyRequests, Octokit::ServerError, wait: :polynomially_longer
  def perform(run)
    run.publish!
  end
end
