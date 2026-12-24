class McpClient
  CLIENTS = {
    "commitkin-codex" => [ "Codex", "http://127.0.0.1:47831/callback" ],
    "commitkin-claude" => [ "Claude Code", "http://localhost:47832/callback" ]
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
    client && client.last == redirect_uri
  end

  def self.registered(uid, redirect_uri)
    return unless valid_redirect?(uid, redirect_uri)

    Doorkeeper::Application.find_or_create_by!(uid:, name: CLIENTS.fetch(uid).first, redirect_uri:, confidential: false, scopes: SCOPES.join(" "))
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
