class AppsignalRailsLogger < Appsignal::Logger
  # Rails silences individual broadcast sinks using a request-local log level.
  include ActiveSupport::LoggerThreadSafeLevel
end
