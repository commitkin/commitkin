Appsignal.configure do |config|
  config.name = "Commitkin"
  config.push_api_key = ENV["APPSIGNAL_PUSH_API_KEY"]
  config.active = config.env == "production" && config.push_api_key.present?
  config.revision = ENV["KAMAL_VERSION"]
  config.ignore_actions += %w[Uptime#homepage Maintenance#success Runner#heartbeat]
  config.send_params = false
  config.send_session_data = false
  # Erasure receipt URLs contain signed credentials, including in Rack's path fields.
  config.filter_metadata = %w[path request_path]
  config.request_headers -= %w[PATH_INFO REQUEST_PATH]
end
