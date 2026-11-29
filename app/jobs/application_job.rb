class ApplicationJob < ActiveJob::Base
  self.enqueue_after_transaction_commit = true

  # Automatically retry jobs that encountered a deadlock
  retry_on ActiveRecord::Deadlocked

  # A revoked installation token is evicted before this is raised, so one retry gets a new token.
  retry_on Octokit::Unauthorized, attempts: 2

  # Most jobs are safe to ignore if the underlying records are no longer available
  discard_on ActiveJob::DeserializationError
  discard_on GitHubInstallation::SuspendedError
end
