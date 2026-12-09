class AnalyticsDeliveryJob < ApplicationJob
  retry_on Faraday::ConnectionFailed, Faraday::TimeoutError, Faraday::ServerError, Faraday::TooManyRequestsError,
    wait: :polynomially_longer

  def perform(event)
    event.deliver!
  end
end
