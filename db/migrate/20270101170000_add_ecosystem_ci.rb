class AddEcosystemCi < ActiveRecord::Migration[8.1]
  disable_ddl_transaction!

  def up
    add_enum_value :webhook_event, "issue_comment", if_not_exists: true
    create_enum :comparison_trigger, %w[pull_request schedule manual comment]

    create_table :ecosystem_suites, id: :uuid, default: -> { "uuidv7()" } do |t|
      t.references :library, null: false, type: :uuid, foreign_key: true
      t.string :name, null: false
      t.string :repository_full_name, null: false
      t.string :branch, null: false, default: "main"
      t.string :runtime, null: false, default: "26"
      t.string :package_manager
      t.integer :timeout_minutes, null: false, default: 30
      t.boolean :enabled, null: false, default: true
      t.jsonb :browsers, null: false, default: []
      t.jsonb :config, null: false, default: {}
      t.string :last_status
      t.integer :consecutive_failures, null: false, default: 0
      t.integer :flaky_count, null: false, default: 0
      t.datetime :last_run_at
      t.timestamps
    end
    add_index :ecosystem_suites, [ :library_id, :name ], unique: true, algorithm: :concurrently

    create_table :ecosystem_schedules, id: :uuid, default: -> { "uuidv7()" } do |t|
      t.references :library, null: false, type: :uuid, foreign_key: true
      t.string :name, null: false
      t.string :cron, null: false
      t.string :ref, null: false, default: "main"
      t.string :mode, null: false, default: "single"
      t.jsonb :suite_names, null: false, default: []
      t.boolean :enabled, null: false, default: true
      t.datetime :next_run_at
      t.datetime :last_run_at
      t.timestamps
    end
    add_index :ecosystem_schedules, [ :library_id, :name ], unique: true, algorithm: :concurrently
    add_index :ecosystem_schedules, [ :enabled, :next_run_at ], algorithm: :concurrently

    create_table :notification_channels, id: :uuid, default: -> { "uuidv7()" } do |t|
      t.references :library, null: false, type: :uuid, foreign_key: true
      t.string :kind, null: false, default: "discord"
      t.string :name, null: false
      t.text :webhook_url, null: false
      t.jsonb :events, null: false, default: %w[completed]
      t.boolean :enabled, null: false, default: true
      t.datetime :last_notified_at
      t.string :last_error
      t.timestamps
    end
    add_index :notification_channels, [ :library_id, :name ], unique: true, algorithm: :concurrently

    change_column_null :comparisons, :number, true
    add_column :comparisons, :trigger, :comparison_trigger, null: false, default: "pull_request"
    add_column :comparisons, :ref, :string
    add_column :comparisons, :mode, :string, null: false, default: "differential"
    add_reference :comparisons, :ecosystem_schedule, type: :uuid, index: { algorithm: :concurrently }
    add_foreign_key :comparisons, :ecosystem_schedules, on_delete: :nullify, validate: false
    validate_foreign_key :comparisons, :ecosystem_schedules
    add_column :comparisons, :triggered_by_login, :string
    add_column :comparisons, :trigger_comment_id, :bigint
    add_column :comparisons, :summary_comment_id, :bigint
    remove_index :comparisons, name: :index_comparisons_on_revision, algorithm: :concurrently
    add_index :comparisons, [ :library_id, :number, :base_sha, :head_sha ],
      unique: true, where: "(number IS NOT NULL)", name: :index_comparisons_on_revision, algorithm: :concurrently

    add_reference :executions, :ecosystem_suite, type: :uuid, index: { algorithm: :concurrently }
    add_foreign_key :executions, :ecosystem_suites, on_delete: :nullify, validate: false
    validate_foreign_key :executions, :ecosystem_suites
    add_column :executions, :attempt, :integer, null: false, default: 1
    add_column :executions, :execution_mode, :string, null: false, default: "differential"
    add_column :executions, :substitution_evidence, :jsonb, null: false, default: {}
    add_column :executions, :verdict_detail, :string
    remove_index :executions, name: :index_executions_on_comparison_id_and_consumer_id, algorithm: :concurrently
    add_index :executions, [ :comparison_id, :consumer_id, :attempt ],
      unique: true, where: "(comparison_id IS NOT NULL AND consumer_id IS NOT NULL)",
      name: :index_executions_on_comparison_consumer_attempt, algorithm: :concurrently
    add_index :executions, [ :comparison_id, :ecosystem_suite_id, :attempt ],
      unique: true, where: "(comparison_id IS NOT NULL AND ecosystem_suite_id IS NOT NULL)",
      name: :index_executions_on_comparison_suite_attempt, algorithm: :concurrently
  end

  def down
    remove_index :executions, name: :index_executions_on_comparison_suite_attempt, algorithm: :concurrently
    remove_index :executions, name: :index_executions_on_comparison_consumer_attempt, algorithm: :concurrently
    add_index :executions, [ :comparison_id, :consumer_id ],
      unique: true, where: "(comparison_id IS NOT NULL)",
      name: :index_executions_on_comparison_id_and_consumer_id, algorithm: :concurrently
    safety_assured do
      remove_column :executions, :verdict_detail
      remove_column :executions, :substitution_evidence
      remove_column :executions, :execution_mode
      remove_column :executions, :attempt
      remove_reference :executions, :ecosystem_suite
    end

    remove_index :comparisons, name: :index_comparisons_on_revision, algorithm: :concurrently
    add_index :comparisons, [ :library_id, :number, :base_sha, :head_sha ],
      unique: true, name: :index_comparisons_on_revision, algorithm: :concurrently
    safety_assured do
      remove_column :comparisons, :summary_comment_id
      remove_column :comparisons, :trigger_comment_id
      remove_column :comparisons, :triggered_by_login
      remove_reference :comparisons, :ecosystem_schedule
      remove_column :comparisons, :mode
      remove_column :comparisons, :ref
      remove_column :comparisons, :trigger
      change_column_null :comparisons, :number, false
    end

    drop_table :notification_channels
    drop_table :ecosystem_schedules
    drop_table :ecosystem_suites
    drop_enum :comparison_trigger
  end
end
