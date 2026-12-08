OmniAuth.config.logger = Rails.logger
OmniAuth.config.request_validation_phase = OmniAuth::AuthenticityTokenProtection.new(key: :_csrf_token)

# Bind a callback to an initiation time supplied by this server, including across account deletion.
OmniAuth.config.before_request_phase = ->(env) {
  params = env.fetch("rack.session").fetch("omniauth.params")
  params["started_at"] = Time.current.to_f
  if params["erasure_session"].present?
    strategy = env.fetch("omniauth.strategy")
    strategy.options.authorize_params = strategy.options.authorize_params.merge(prompt: "select_account") if strategy.name == "github"
  end
}

Rails.application.config.middleware.use OmniAuth::Builder do
  provider :developer, fields: [ :login ], uid_field: :login, form: true if Rails.env.development?
  github_app = Rails.application.config.x.github_app
  if !ENV.key?("SECRET_KEY_BASE_DUMMY") && (Rails.env.production? || github_app.client_secret.present?)
    provider :github, github_app.client_id, github_app.client_secret!
  end
end
