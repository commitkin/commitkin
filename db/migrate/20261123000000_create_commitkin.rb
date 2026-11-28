class CreateCommitkin < ActiveRecord::Migration[8.1]
  def change
    create_table "github_installations", id: :uuid, default: -> { "uuidv7()" } do |t|
      t.uuid "account_id", null: false
      t.string "account_type", null: false
      t.datetime "created_at", null: false
      t.string "default_access_tokens_url"
      t.datetime "github_created_at"
      t.integer "github_id", null: false
      t.datetime "github_updated_at"
      t.string "html_url"
      t.jsonb "permissions", default: {}, null: false
      t.string "repository_selection"
      t.datetime "suspended_at"
      t.datetime "updated_at", null: false
      t.index [ "account_type", "account_id" ], name: "index_github_installations_on_account_type_and_account_id"
      t.index [ "github_id" ], name: "index_github_installations_on_github_id", unique: true
    end

    create_table "github_organizations", id: :uuid, default: -> { "uuidv7()" } do |t|
      t.string "avatar_url"
      t.datetime "created_at", null: false
      t.bigint "github_id", null: false
      t.string "login", null: false
      t.string "node_id", null: false
      t.datetime "updated_at", null: false
      t.index [ "github_id" ], name: "index_github_organizations_on_github_id", unique: true
      t.index [ "login" ], name: "index_github_organizations_on_login"
      t.index [ "node_id" ], name: "index_github_organizations_on_node_id", unique: true
    end

    create_table "github_users", id: :uuid, default: -> { "uuidv7()" } do |t|
      t.string "avatar_url"
      t.datetime "created_at", null: false
      t.bigint "github_id", null: false
      t.string "login", null: false
      t.string "node_id", null: false
      t.string "type"
      t.datetime "updated_at", null: false
      t.index [ "github_id" ], name: "index_github_users_on_github_id", unique: true
      t.index [ "login" ], name: "index_github_users_on_login"
      t.index [ "node_id" ], name: "index_github_users_on_node_id", unique: true
    end

    create_table "repositories", id: :uuid, default: -> { "uuidv7()" } do |t|
      t.boolean "archived", default: false, null: false
      t.datetime "created_at", null: false
      t.string "default_branch"
      t.integer "github_id", null: false
      t.uuid "github_installation_id", null: false
      t.string "name", null: false
      t.string "node_id", null: false
      t.boolean "private", default: false, null: false
      t.datetime "updated_at", null: false
      t.index [ "github_id" ], name: "index_repositories_on_github_id", unique: true
      t.index [ "github_installation_id" ], name: "index_repositories_on_github_installation_id"
      t.index [ "node_id" ], name: "index_repositories_on_node_id", unique: true
    end

    create_table "sessions", id: :uuid, default: -> { "uuidv7()" } do |t|
      t.datetime "created_at", null: false
      t.string "ip_address"
      t.datetime "updated_at", null: false
      t.string "user_agent"
      t.uuid "user_id", null: false
      t.index [ "user_id" ], name: "index_sessions_on_user_id"
    end

    create_table "user_github_installations", id: :uuid, default: -> { "uuidv7()" } do |t|
      t.datetime "created_at", null: false
      t.uuid "github_installation_id", null: false
      t.string "role"
      t.datetime "synced_at", null: false
      t.datetime "updated_at", null: false
      t.uuid "user_id", null: false
      t.index [ "github_installation_id" ], name: "index_user_github_installations_on_github_installation_id"
      t.index [ "user_id", "github_installation_id" ], name: "index_user_github_installations_on_user_and_installation", unique: true
      t.index [ "user_id" ], name: "index_user_github_installations_on_user_id"
    end

    create_table "users", id: :uuid, default: -> { "uuidv7()" } do |t|
      t.string "avatar_url"
      t.datetime "created_at", null: false
      t.string "email"
      t.text "github_access_token"
      t.bigint "github_id", null: false
      t.text "github_refresh_token"
      t.datetime "github_token_expires_at"
      t.uuid "github_user_id", null: false
      t.datetime "installations_synced_at"
      t.string "name"
      t.datetime "updated_at", null: false
      t.index [ "github_id" ], name: "index_users_on_github_id", unique: true
      t.index [ "github_user_id" ], name: "index_users_on_github_user_id", unique: true
    end

    create_table "webhook_deliveries", id: :uuid, default: -> { "uuidv7()" } do |t|
      t.datetime "created_at", null: false
      t.string "delivery_id", null: false
      t.integer "event", default: 0, null: false
      t.jsonb "payload", null: false
      t.datetime "processed_at"
      t.datetime "updated_at", null: false
      t.index [ "delivery_id" ], name: "index_webhook_deliveries_on_delivery_id", unique: true
    end

    # All referenced tables are created in this initial transaction.
    safety_assured do
      add_foreign_key "repositories", "github_installations"
      add_foreign_key "sessions", "users"
      add_foreign_key "user_github_installations", "github_installations"
      add_foreign_key "user_github_installations", "users"
      add_foreign_key "users", "github_users"
    end
  end
end
