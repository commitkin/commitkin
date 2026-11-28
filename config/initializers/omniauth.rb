OmniAuth.config.logger = Rails.logger
OmniAuth.config.request_validation_phase = OmniAuth::AuthenticityTokenProtection.new(key: :_csrf_token)

Rails.application.config.middleware.use OmniAuth::Builder do
  provider :developer if Rails.env.development?
  if !ENV.key?("SECRET_KEY_BASE_DUMMY") && (Rails.env.production? || ENV["GITHUB_APP_CLIENT_SECRET"].present?)
    provider :github,
             Rails.application.config.x.github_app.client_id,
             ENV.fetch("GITHUB_APP_CLIENT_SECRET") { Rails.application.credentials.github_app.client_secret! },
             scope: "user:email,read:org"
  end
end
