class MCPConnection < ApplicationRecord
  NAME_LIMIT = 80
  Summary = Data.define(:application, :diagnostics, :name, :last_used_at)

  belongs_to :user
  belongs_to :application, class_name: "Doorkeeper::Application"

  normalizes :name, with: ->(value) { value.strip.presence }
  validates :name, length: { maximum: NAME_LIMIT }, format: { without: /[\p{Cc}\p{Cf}]/ }, allow_nil: true

  def self.prune
    same_connection = "resource_owner_id = mcp_connections.user_id AND application_id = mcp_connections.application_id"
    # An expired access token can still be refreshed. Only grants expire without revocation.
    tokens = Doorkeeper::AccessToken.where(same_connection).where(revoked_at: nil)
    grants = Doorkeeper::AccessGrant.where(same_connection).where(revoked_at: nil)
      .where("created_at + expires_in * INTERVAL '1 second' >= ?", Time.current)

    where("NOT EXISTS (?) AND NOT EXISTS (?)", tokens.select(1), grants.select(1)).delete_all
  end
end

# == Schema Information
#
# Table name: mcp_connections
# Database name: primary
#
#  id             :uuid             not null, primary key
#  last_used_at   :datetime
#  name           :string
#  application_id :uuid             not null
#  user_id        :uuid             not null
#
# Indexes
#
#  index_mcp_connections_on_application_id              (application_id)
#  index_mcp_connections_on_user_id_and_application_id  (user_id,application_id) UNIQUE
#
# Foreign Keys
#
#  fk_rails_...  (application_id => oauth_applications.id) ON DELETE => cascade
#  fk_rails_...  (user_id => users.id) ON DELETE => cascade
#
