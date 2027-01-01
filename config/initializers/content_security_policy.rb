# Enforced on regular pages and HTML exception responses.
Rails.application.configure do
  config.content_security_policy do |policy|
    policy.default_src :self
    policy.script_src :self
    policy.style_src :self
    policy.img_src :self, :data, "https://avatars.githubusercontent.com"
    policy.font_src :self
    connections = [ :self ]
    connections << "https://appsignal-endpoint.net" if Rails.configuration.x.appsignal_frontend_key.present?
    if Rails.configuration.x.posthog_project_token.present? && Rails.configuration.x.posthog_ingestion_host.present?
      connections << Rails.configuration.x.posthog_ingestion_host
    end
    policy.connect_src(*connections)
    policy.object_src :none
    policy.base_uri :self
    policy.frame_ancestors :none
    # Sign-in posts to OmniAuth, which redirects the form to GitHub.
    policy.form_action :self, "https://github.com"
  end

  # The import map and Turbo's progress bar are inline. Turbo ignores nonce differences when it
  # compares head elements across visits, so a fresh nonce per response is safe.
  config.content_security_policy_nonce_generator = ->(_request) { SecureRandom.base64(16) }
  config.content_security_policy_nonce_directives = %w[script-src style-src]
end
