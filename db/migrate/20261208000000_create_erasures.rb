class CreateErasures < ActiveRecord::Migration[8.1]
  def change
    create_table :erasures, id: :uuid, default: -> { "uuidv7()" } do |t|
      t.string :owner_key, null: false
      t.string :installation_key
      t.uuid :user_record_id
      t.uuid :account_record_id
      t.bigint :installation_number
      t.text :grant_token
      t.datetime :completed_at
      t.timestamps
      t.index :installation_key, unique: true
      t.index :owner_key, unique: true, where: "completed_at IS NULL"
    end
  end
end
