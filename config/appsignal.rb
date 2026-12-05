Appsignal.configure do |config|
  config.name = "Commitkin"
  config.push_api_key = ENV["APPSIGNAL_PUSH_API_KEY"]
  config.active = config.env == "production" && config.push_api_key.present?
end
