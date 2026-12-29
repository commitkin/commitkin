class MCPClient
  READ = "commitkin:read"
  DIAGNOSTICS = "commitkin:diagnostics"
  SCOPES = [ READ, DIAGNOSTICS ].freeze
  # Browsers reject IPv6 literals in the consent page's CSP form-action directive.
  LOOPBACK = %r{\A(?<origin>http://(?:127\.0\.0\.1|localhost))(?::(?<port>[1-9]\d{0,4}))?(?<path>/[a-zA-Z0-9._~/-]*)\z}

  def self.resource
    "#{Rails.configuration.x.compatibility_origin}/mcp"
  end

  def self.prune
    MCPConnection.prune
    Doorkeeper::AccessGrant.where(created_at: ...1.day.ago).in_batches.delete_all
    Doorkeeper::AccessToken.where(revoked_at: ...1.day.ago).in_batches.delete_all
    Doorkeeper::Application.where(created_at: ...1.hour.ago).where.missing(:access_grants, :access_tokens).in_batches.delete_all
  end

  def self.callback(uri, require_port: false)
    return unless uri.is_a?(String) && uri.bytesize <= 1024

    match = LOOPBACK.match(uri)
    return unless match
    return if require_port && !match[:port]
    return if match[:port] && match[:port].to_i > 65_535
    return if match[:path].split("/").intersect?(%w[. ..])

    match[:origin] + match[:path]
  end

  def self.valid_redirect?(registered_uris, redirect_uri)
    requested = callback(redirect_uri, require_port: true)
    requested && registered_uris.split.any? { |uri| callback(uri) == requested }
  end

  def self.with_token_exchange(credential, &)
    return unless credential && credential.resource == resource

    with_locked_owner(credential, &)
  end

  def self.with_token_revocation(token)
    with_locked_owner(token) do |owner|
      yield
      owner.mcp_connections.where(application_id: token.application_id).prune
    end
  end

  def self.with_locked_owner(credential)
    # Match account revocation's lock order before Doorkeeper changes the credential.
    User.transaction do
      owner = User.lock.find_by(id: credential.resource_owner_id)
      return unless owner

      yield owner
      true
    end
  end
  private_class_method :with_locked_owner
end
