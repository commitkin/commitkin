class CreateMCPConnections < ActiveRecord::Migration[8.1]
  def change
    create_table :mcp_connections, id: :uuid, default: -> { "uuidv7()" } do |t|
      t.references :user, type: :uuid, null: false, index: false, foreign_key: { on_delete: :cascade }
      t.references :application, type: :uuid, null: false, foreign_key: { to_table: :oauth_applications, on_delete: :cascade }
      t.string :name
      t.datetime :last_used_at
      t.index [ :user_id, :application_id ], unique: true
    end
  end
end
