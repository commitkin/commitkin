class CreateCompatibilityChecks < ActiveRecord::Migration[8.1]
  def change
    create_table :libraries, id: :uuid do |t|
      t.references :repository, type: :uuid, null: false, foreign_key: true
      t.string :name, null: false
      t.string :gemspec_path, null: false
      t.timestamps
      t.index [ :repository_id ], unique: true, name: "one_library_per_repository"
    end

    create_table :consumers, id: :uuid do |t|
      t.references :library, type: :uuid, null: false, foreign_key: true
      t.references :repository, type: :uuid, null: false, foreign_key: true
      t.string :lockfile, null: false
      t.string :version, null: false
      t.boolean :direct, null: false
      t.string :command
      t.string :configuration_key
      t.string :state, null: false, default: "discovered"
      t.datetime :verified_at
      t.timestamps
      t.index [ :library_id, :repository_id, :lockfile ], unique: true
    end

    create_table :compatibility_runs, id: :uuid do |t|
      t.references :library, type: :uuid, null: false, foreign_key: true
      t.integer :number, null: false
      t.string :base_sha, null: false
      t.string :head_sha, null: false
      t.string :merge_sha
      t.bigint :check_id
      t.string :status, null: false, default: "pending"
      t.timestamps
      t.index [ :library_id, :number, :base_sha, :head_sha ], unique: true
    end

    create_table :executions, id: :uuid do |t|
      t.references :consumer, type: :uuid, foreign_key: { on_delete: :nullify }
      t.references :compatibility_run, type: :uuid, foreign_key: true
      t.string :configuration_key, null: false
      t.string :base_sha, null: false
      t.string :candidate_sha, null: false
      t.string :consumer_sha
      t.string :command, null: false
      t.bigint :workflow_run_id
      t.string :status, null: false, default: "pending"
      t.string :reason
      t.jsonb :evidence, null: false, default: {}
      t.timestamps
      t.index [ :compatibility_run_id, :consumer_id ], unique: true
    end
  end
end
