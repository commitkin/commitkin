class UserAccessRefreshJob < ApplicationJob
  limits_concurrency key: ->(user) { user.id }, on_conflict: :discard

  discard_on User::Access::Expired, *Octokit::RATE_LIMITED_ERRORS
  retry_on Octokit::ServerError, Faraday::ConnectionFailed, Faraday::TimeoutError, wait: :polynomially_longer, attempts: 2

  def perform(user)
    user.access(fresh: true).refresh_cached_access
  end
end
