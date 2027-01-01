class NotifyComparisonJob < ApplicationJob
  retry_on Faraday::ConnectionFailed, Faraday::TimeoutError, Faraday::ServerError, wait: :polynomially_longer, attempts: 3

  def perform(comparison)
    return unless comparison.completed?

    run_url = Rails.configuration.x.compatibility_origin + Rails.application.routes.url_helpers.comparison_path(comparison)
    comparison.library.notification_channels.enabled.find_each do |channel|
      channel.deliver_comparison!(comparison, run_url:)
    end
  end
end
