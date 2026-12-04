OmniAuth.config.logger = Rails.logger
OmniAuth.config.request_validation_phase = OmniAuth::AuthenticityTokenProtection.new(key: :_csrf_token)

Rails.application.config.middleware.use OmniAuth::Builder do
  provider :developer, fields: [ :login ], uid_field: :login, form: true if Rails.env.development?
  github_app = Rails.application.config.x.github_app
  if !ENV.key?("SECRET_KEY_BASE_DUMMY") && (Rails.env.production? || github_app.client_secret.present?)
    provider :github, github_app.client_id, github_app.client_secret!
  end
end
