require "test_helper"

class GitHubActionsIdentityTest < ActiveSupport::TestCase
  JWKS_URL = "https://token.actions.githubusercontent.com/.well-known/jwks"

  setup do
    @cache = ActiveSupport::Cache::MemoryStore.new
    @claims = { "iss" => GitHubActionsIdentity::ISSUER, "aud" => "runner", "exp" => 5.minutes.from_now.to_i,
      "repository_id" => "12", "workflow_sha" => "a" * 40, "workflow_ref" => "org/app/.github/workflows/test.yml@refs/heads/main",
      "run_id" => "42", "run_attempt" => "1" }
  end

  test "accepts only current GitHub tokens intended for the audience" do
    key = OpenSSL::PKey::RSA.generate(2048)
    jwk = JWT::JWK.new(key)
    stub_request(:get, JWKS_URL).to_return_json(body: { keys: [ jwk.export ] })
    token = ->(body) { JWT.encode(body, key, "RS256", kid: jwk.kid) }

    assert_equal "42", verify(token.call(@claims))["run_id"]
    assert_raises(JWT::DecodeError) { verify(token.call(@claims.merge("aud" => "other"))) }
    assert_raises(JWT::DecodeError) { verify(token.call(@claims.merge("exp" => 2.minutes.ago.to_i))) }
  end

  test "a connection timeout retries once and caches the recovered keys" do
    key = OpenSSL::PKey::RSA.generate(2048)
    jwk = JWT::JWK.new(key)
    token = JWT.encode(@claims, key, "RS256", kid: jwk.kid)
    jwks = stub_request(:get, JWKS_URL).to_raise(Net::OpenTimeout).then.to_return_json(body: { keys: [ jwk.export ] })

    2.times { assert_equal "42", verify(token)["run_id"] }
    assert_requested jwks, times: 2
  end

  test "a second connection timeout propagates without caching a failure" do
    key = OpenSSL::PKey::RSA.generate(2048)
    token = JWT.encode(@claims, key, "RS256", kid: "test")
    jwks = stub_request(:get, JWKS_URL).to_raise(Net::OpenTimeout)

    assert_raises(Net::OpenTimeout) { verify(token) }
    assert_requested jwks, times: 2
    refute @cache.exist?(GitHubActionsIdentity::KEYS_CACHE_KEY)
  end

  test "a token signed with a rotated key refetches the key set once" do
    old_key, new_key = 2.times.map { OpenSSL::PKey::RSA.generate(2048) }
    old_jwk, new_jwk = JWT::JWK.new(old_key), JWT::JWK.new(new_key)
    jwks = stub_request(:get, JWKS_URL)
      .to_return_json(body: { keys: [ old_jwk.export ] }).then.to_return_json(body: { keys: [ old_jwk.export, new_jwk.export ] })

    verify(JWT.encode(@claims, old_key, "RS256", kid: old_jwk.kid))
    assert_equal "42", verify(JWT.encode(@claims, new_key, "RS256", kid: new_jwk.kid))["run_id"]
    assert_requested jwks, times: 2

    assert_raises(JWT::DecodeError) { verify(JWT.encode(@claims, old_key, "RS256", kid: "unknown")) }
    assert_requested jwks, times: 2
  end

  private

  def verify(token)
    GitHubActionsIdentity.verify(token, audience: "runner", cache: @cache)
  end
end
