class McpClient
  CLIENTS = {
    "commitkin-codex" => [ "Codex", "http://127.0.0.1/callback" ],
    "commitkin-claude" => [ "Claude Code", "http://localhost/callback" ]
  }.freeze
  READ = "commitkin:read"
  DIAGNOSTICS = "commitkin:diagnostics"
  SCOPES = [ READ, DIAGNOSTICS ].freeze

  def self.resource
    "#{Rails.configuration.x.compatibility_origin}/mcp"
  end

  def self.prune
    Doorkeeper::AccessGrant.where(created_at: ...1.day.ago).in_batches.delete_all
    Doorkeeper::AccessToken.where(revoked_at: ...1.day.ago).in_batches.delete_all
  end

  def self.valid_redirect?(uid, redirect_uri)
    client = CLIENTS[uid]
    return false unless client && redirect_uri.is_a?(String)

    match = %r{\A(?<origin>http://[^/:]+):(?<port>[1-9]\d{0,4})(?<path>/.*)\z}.match(redirect_uri)
    return false unless match && match[:port].to_i <= 65_535

    callback = match[:origin] + match[:path]
    return true if callback == client.last

    # Without a configured callback, Codex appends a server ID derived from the MCP URL.
    uid == "commitkin-codex" && callback == "#{client.last}/#{codex_callback_id}"
  end

  def self.codex_callback_id
    Base64.urlsafe_encode64(Digest::SHA256.digest(resource).byteslice(0, 9))
  end
  private_class_method :codex_callback_id

  def self.registered(uid)
    return unless CLIENTS.key?(uid)

    name, redirect_uri = CLIENTS.fetch(uid)
    Doorkeeper::Application.find_or_create_by!(uid:, name:, confidential: false, scopes: SCOPES.join(" ")) do |application|
      application.redirect_uri = redirect_uri
    end
  end

  def self.with_token_exchange(credential)
    return unless credential && credential.resource == resource

    # Match account revocation's lock order. Doorkeeper rechecks and locks the credential.
    User.transaction do
      return unless User.lock.find_by(id: credential.resource_owner_id)

      yield
      true
    end
  end
end
