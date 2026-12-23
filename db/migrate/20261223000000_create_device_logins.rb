class CreateDeviceLogins < ActiveRecord::Migration[8.1]
  def change
    create_table :cli_device_authorizations, id: :uuid, default: -> { "uuidv7()" } do |t|
      t.references :user, type: :uuid, foreign_key: { on_delete: :cascade }
      t.string :device_name, null: false
      t.string :device_code_digest, null: false, index: { unique: true }
      t.string :user_code_digest, null: false, index: { unique: true }
      t.datetime :expires_at, null: false, index: true
      t.datetime :denied_at
      t.timestamps
    end

    create_table :cli_sessions, id: :uuid, default: -> { "uuidv7()" } do |t|
      t.references :user, type: :uuid, null: false, foreign_key: { on_delete: :cascade }
      t.string :device_name, null: false
      t.string :token_digest, null: false, index: { unique: true }
      t.timestamps
    end
  end
end
