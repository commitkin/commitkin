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

  test "a token signed with a rotated key refetches the key set once" do
    old_key, new_key = 2.times.map { OpenSSL::PKey::RSA.generate(2048) }
    old_jwk, new_jwk = JWT::JWK.new(old_key), JWT::JWK.new(new_key)
    jwks = stub_request(:get, "https://token.actions.githubusercontent.com/.well-known/jwks")
      .to_return_json(body: { keys: [ old_jwk.export ] }).then.to_return_json(body: { keys: [ old_jwk.export, new_jwk.export ] })
    claims = { "iss" => GitHubActionsIdentity::ISSUER, "aud" => GitHubActionsIdentity::AUDIENCE, "exp" => 5.minutes.from_now.to_i,
      "repository_id" => "12", "workflow_sha" => "a" * 40, "workflow_ref" => "org/app/.github/workflows/test.yml@refs/heads/main",
      "run_id" => "42", "run_attempt" => "1" }
    cache = ActiveSupport::Cache::MemoryStore.new

    GitHubActionsIdentity.verify(JWT.encode(claims, old_key, "RS256", kid: old_jwk.kid), cache:)
    assert_equal "42", GitHubActionsIdentity.verify(JWT.encode(claims, new_key, "RS256", kid: new_jwk.kid), cache:)["run_id"]
    assert_requested jwks, times: 2

    assert_raises(JWT::DecodeError) { GitHubActionsIdentity.verify(JWT.encode(claims, old_key, "RS256", kid: "unknown"), cache:) }
    assert_requested jwks, times: 2
  end
end
