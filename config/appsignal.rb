# AppSignal reports from production once credentials hold appsignal.push_api_key, and reads the deploy revision from KAMAL_VERSION.
Appsignal.configure do |config|
  config.name = "Commitkin"
  config.push_api_key = Rails.application.credentials.dig(:appsignal, :push_api_key)
  config.active = config.env == "production" && config.push_api_key.present?
end
