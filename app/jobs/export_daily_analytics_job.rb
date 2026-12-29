class ExportDailyAnalyticsJob < ActiveJob::Base
  queue_as :solid_queue_recurring
  retry_on Faraday::ConnectionFailed, Faraday::TimeoutError, Faraday::ServerError, wait: :polynomially_longer
  after_perform { AppsignalFilter.ignore_maintenance(self) }

  def perform
    AnalyticsCounter.export_closed_days
  end
end
