class CreateProductAnalytics < ActiveRecord::Migration[8.1]
  def change
    create_table :analytics_consents, id: :uuid do |t|
      t.references :user, type: :uuid, foreign_key: { on_delete: :cascade }
      t.datetime :revoked_at
      t.timestamps
    end

    create_table :analytics_registrations, id: :uuid do |t|
      t.references :library, null: false, type: :uuid, index: { unique: true }, foreign_key: { on_delete: :cascade }
      t.references :analytics_consent, null: false, type: :uuid, foreign_key: { on_delete: :cascade }
    end

    create_table :analytics_events, id: :uuid do |t|
      t.references :analytics_consent, null: false, type: :uuid, foreign_key: { on_delete: :cascade }
      t.string :name, null: false
      t.uuid :distinct_id, null: false
      t.jsonb :properties, null: false, default: {}
      t.datetime :created_at, null: false
      t.datetime :delivered_at
      t.index :distinct_id, unique: true, where: "name = 'first_downstream_check_completed'", name: "one_activation_per_maintainer"
      t.index :created_at, where: "delivered_at IS NULL"
    end

    add_column :erasures, :analytics_ids, :uuid, array: true
  end
end
