class CreateMCPAuthorizations < ActiveRecord::Migration[8.1]
  def change
    create_table :oauth_applications, id: :uuid, default: -> { "uuidv7()" } do |t|
      t.string :name, null: false
      t.string :uid, null: false, index: { unique: true }
      t.string :secret
      t.string :redirect_uri, null: false
      t.string :scopes, null: false
      t.boolean :confidential, null: false
      t.timestamps
    end

    create_table :oauth_access_grants, id: :uuid, default: -> { "uuidv7()" } do |t|
      authorization_fields(t)
      t.string :redirect_uri, null: false
      t.string :code_challenge, null: false
      t.string :code_challenge_method, null: false
    end

    create_table :oauth_access_tokens, id: :uuid, default: -> { "uuidv7()" } do |t|
      authorization_fields(t)
      t.string :refresh_token, null: false, index: { unique: true }
    end
  end

  private

  def authorization_fields(t)
    t.references :resource_owner, type: :uuid, null: false, foreign_key: { to_table: :users, on_delete: :cascade }
    t.references :application, type: :uuid, null: false, foreign_key: { to_table: :oauth_applications, on_delete: :cascade }
    t.string :token, null: false, index: { unique: true }
    t.string :resource, null: false
    t.integer :expires_in, null: false
    t.string :scopes, null: false
    t.datetime :created_at, null: false
    t.datetime :revoked_at
  end
end
