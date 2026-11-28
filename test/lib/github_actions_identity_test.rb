require "test_helper"

class GitHubActionsIdentityTest < ActiveSupport::TestCase
  test "accepts only current GitHub tokens intended for the compatibility runner" do
    key = OpenSSL::PKey::RSA.generate(2048)
    jwk = JWT::JWK.new(key)
    stub_request(:get, "https://token.actions.githubusercontent.com/.well-known/jwks").to_return_json(body: { keys: [ jwk.export ] })
    claims = { "iss" => GitHubActionsIdentity::ISSUER, "aud" => GitHubActionsIdentity::AUDIENCE, "exp" => 5.minutes.from_now.to_i,
      "repository_id" => "12", "workflow_sha" => "a" * 40, "workflow_ref" => "org/app/.github/workflows/test.yml@refs/heads/main",
      "run_id" => "42", "run_attempt" => "1" }
    token = ->(body) { JWT.encode(body, key, "RS256", kid: jwk.kid) }
    assert_equal "42", GitHubActionsIdentity.verify(token.call(claims))["run_id"]
    assert_raises(JWT::DecodeError) { GitHubActionsIdentity.verify(token.call(claims.merge("aud" => "other"))) }
    assert_raises(JWT::DecodeError) { GitHubActionsIdentity.verify(token.call(claims.merge("exp" => 2.minutes.ago.to_i))) }
  end
end
