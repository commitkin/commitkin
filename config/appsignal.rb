# AppSignal activates when APPSIGNAL_PUSH_API_KEY is set and reads the deploy revision from KAMAL_VERSION.
Appsignal.configure do |config|
  config.name = "Commitkin"
end
