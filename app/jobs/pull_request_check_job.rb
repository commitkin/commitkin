class PullRequestCheckJob < ApplicationJob
  limits_concurrency key: ->(library, number) { [ library.id, number ] }
  discard_on Octokit::NotFound
  retry_on(*Octokit::RATE_LIMITED_ERRORS, Octokit::ServerError, Faraday::ConnectionFailed, Faraday::TimeoutError, wait: :polynomially_longer)

  # GitHub computes the test merge asynchronously, so check again shortly while it is pending.
  def perform(library, number)
    comparison = Comparison.refresh(library, number)
    self.class.set(wait: 15.seconds).perform_later(library, number) if comparison&.awaiting_merge?
  end
end
