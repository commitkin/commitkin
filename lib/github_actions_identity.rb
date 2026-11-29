require "net/http"
require "json"
require "jwt"

class GitHubActionsIdentity
  ISSUER = "https://token.actions.githubusercontent.com"
  AUDIENCE = "commitkin-compatibility"
  JWKS = URI("#{ISSUER}/.well-known/jwks")
  KEYS_CACHE_KEY = "github-actions-oidc-keys"

  def self.verify(token, cache: Rails.cache)
    # GitHub rotates signing keys. A token with an unknown key id refetches the key set, at most
    # once a minute so forged key ids cannot force a request each time.
    loader = ->(options) do
      if options[:kid_not_found] && cache.write("#{KEYS_CACHE_KEY}/refetch", true, expires_in: 1.minute, unless_exist: true)
        cache.delete(KEYS_CACHE_KEY)
      end
      cache.fetch(KEYS_CACHE_KEY, expires_in: 10.minutes) { fetch_keys }
    end
    JWT.decode(token, nil, true, algorithms: [ "RS256" ], jwks: loader, iss: ISSUER, verify_iss: true,
      aud: AUDIENCE, verify_aud: true, required_claims: %w[exp repository_id workflow_sha workflow_ref run_id run_attempt]).first
  end

  def self.fetch_keys
    response = Net::HTTP.start(JWKS.host, JWKS.port, use_ssl: true, open_timeout: 5, read_timeout: 5) { it.get(JWKS.path) }
    response.value
    JSON.parse(response.body)
  end
  private_class_method :fetch_keys
end
