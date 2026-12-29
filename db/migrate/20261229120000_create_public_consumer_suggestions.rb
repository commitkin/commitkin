class CreatePublicConsumerSuggestions < ActiveRecord::Migration[8.1]
  def change
    create_table :public_consumer_suggestions, id: :uuid, default: -> { "uuidv7()" } do |t|
      t.references :library, null: false, type: :uuid, foreign_key: { on_delete: :cascade }, index: false
      t.string :repository_full_name, null: false
      t.string :canonical_module, null: false
      t.string :module_version
      t.string :discovery_source, null: false, default: "automatic"
      t.string :vanity_source
      t.integer :stars, null: false, default: 0
      t.integer :dependents_count, null: false, default: 0
      t.integer :requires_count, null: false, default: 0
      t.integer :linked_tests_count, null: false, default: 0
      t.integer :admission_rank, null: false, default: 1
      t.float :diversity_score, null: false, default: 0.0
      t.integer :new_symbols_count, null: false, default: 0
      t.jsonb :symbols, null: false, default: []
      t.jsonb :reasons, null: false, default: []
      t.jsonb :matched_gap_symbols, null: false, default: []
      t.datetime :discovered_at, null: false
      t.datetime :dismissed_at
      t.timestamps
    end

    add_index :public_consumer_suggestions, [ :library_id, :repository_full_name ], unique: true
    add_index :public_consumer_suggestions, [ :library_id, :admission_rank ]
    add_check_constraint :public_consumer_suggestions, "discovery_source IN ('automatic', 'symbol_gap')", name: "public_consumer_suggestions_discovery_source"
    add_check_constraint :public_consumer_suggestions, "admission_rank > 0", name: "public_consumer_suggestions_positive_rank"

    add_column :libraries, :public_discovery_refreshed_at, :datetime
  end
end
