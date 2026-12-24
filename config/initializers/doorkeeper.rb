Doorkeeper.configure do
  base_controller "ApplicationController"
  resource_owner_authenticator { Current.user }
  grant_flows %w[authorization_code]
  default_scopes "commitkin:read"
  optional_scopes "commitkin:diagnostics"
  custom_access_token_attributes [ :resource ]
  authorization_code_expires_in 5.minutes
  access_token_expires_in 1.hour
  use_refresh_token
  force_pkce
  pkce_code_challenge_methods %w[S256]
  hash_token_secrets
  enforce_content_type
  force_ssl_in_redirect_uri { |uri| !%w[localhost 127.0.0.1].include?(uri.host) }
end
