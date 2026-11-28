require "net/http"
require "json"
require "jwt"

class GitHubActionsIdentity
  ISSUER = "https://token.actions.githubusercontent.com"
  AUDIENCE = "commitkin-compatibility"

  def self.verify(token)
    keys = Rails.cache.fetch("github-actions-oidc-keys", expires_in: 10.minutes) do
      response = Net::HTTP.get_response(URI("#{ISSUER}/.well-known/jwks"))
      response.value
      JSON.parse(response.body)
    end
    JWT.decode(token, nil, true, algorithms: [ "RS256" ], jwks: keys, iss: ISSUER, verify_iss: true,
      aud: AUDIENCE, verify_aud: true, required_claims: %w[exp repository_id workflow_sha workflow_ref run_id run_attempt]).first
  end
end
