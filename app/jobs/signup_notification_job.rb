class SignupNotificationJob < ApplicationJob
  retry_on Faraday::ConnectionFailed, Faraday::TimeoutError, Faraday::RequestTimeoutError,
    Faraday::TooManyRequestsError, Faraday::ServerError, wait: :polynomially_longer

  def self.enqueue_after_commit(user)
    # Catch queue failures where the deferred enqueue actually runs, after the account commits.
    ActiveRecord.after_all_transactions_commit do
      Rails.error.handle do
        perform_later(user) || raise(ActiveJob::EnqueueError, "Could not queue signup notification")
      end
    end
  end

  def perform(user)
    user.deliver_signup_notification
  end
end
