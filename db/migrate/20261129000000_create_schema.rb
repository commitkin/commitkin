class CreateSchema < ActiveRecord::Migration[8.1]
  def change
    create_enum "github_account_kind", %w[user organization]

    create_table "github_accounts", id: :uuid, default: -> { "uuidv7()" } do |t|
      t.bigint "github_id", null: false
      t.string "login", null: false
      t.enum "kind", enum_type: "github_account_kind", null: false
      t.timestamps
      t.index [ "github_id" ], unique: true
      t.index "lower((login)::text)", name: "index_github_accounts_on_lower_login"
    end

    create_table "github_installations", id: :uuid, default: -> { "uuidv7()" } do |t|
      t.bigint "github_id", null: false
      t.references "account", type: :uuid, null: false, foreign_key: { to_table: "github_accounts" }, index: { unique: true }
      t.datetime "suspended_at"
      t.timestamps
      t.index [ "github_id" ], unique: true
    end

    create_table "repositories", id: :uuid, default: -> { "uuidv7()" } do |t|
      t.references "github_installation", type: :uuid, null: false, foreign_key: true
      t.bigint "github_id", null: false
      t.string "name", null: false
      t.string "default_branch"
      t.boolean "private", default: false, null: false
      t.boolean "archived", default: false, null: false
      t.string "discovery_sha"
      t.string "discovery_libraries"
      t.string "lockfile_digest"
      t.timestamps
      t.index [ "github_id" ], unique: true
    end

    create_table "users", id: :uuid, default: -> { "uuidv7()" } do |t|
      t.bigint "github_id", null: false
      t.string "login", null: false
      t.string "name"
      t.string "avatar_url"
      t.text "github_access_token"
      t.text "github_refresh_token"
      t.datetime "github_token_expires_at"
      t.string "cli_token_digest"
      t.timestamps
      t.index [ "github_id" ], unique: true
      t.index [ "cli_token_digest" ], unique: true, where: "(cli_token_digest IS NOT NULL)"
    end

    create_table "sessions", id: :uuid, default: -> { "uuidv7()" } do |t|
      t.references "user", type: :uuid, null: false, foreign_key: { on_delete: :cascade }
      t.string "ip_address"
      t.string "user_agent"
      t.timestamps
    end

    create_table "libraries", id: :uuid, default: -> { "uuidv7()" } do |t|
      t.references "repository", type: :uuid, null: false, foreign_key: true, index: { unique: true }
      t.string "name", null: false
      t.string "gemspec_path", null: false
      t.timestamps
    end

    create_table "enrollments", id: :uuid, default: -> { "uuidv7()" } do |t|
      t.bigint "producer_github_id", null: false
      t.bigint "producer_owner_id", null: false
      t.string "producer_name", null: false
      t.bigint "consumer_owner_id", null: false
      t.string "consumer_owner_login", null: false
      t.bigint "consumer_github_id"
      t.boolean "producer_approved", default: false, null: false
      t.boolean "consented_private"
      t.string "lockfile"
      t.boolean "allow_forks", default: false, null: false
      t.datetime "created_at", null: false
      t.datetime "updated_at", null: false
      t.index [ "producer_github_id", "consumer_github_id" ], name: "index_enrollments_on_producer_github_id_and_consumer_github_id", unique: true
      t.index [ "producer_github_id", "consumer_owner_id" ], name: "index_enrollments_on_producer_github_id_and_consumer_owner_id", unique: true, where: "(consumer_github_id IS NULL)"
    end

    create_table "consumers", id: :uuid, default: -> { "uuidv7()" } do |t|
      t.uuid "library_id", null: false
      t.uuid "repository_id", null: false
      t.string "lockfile", null: false
      t.string "version", null: false
      t.boolean "direct", null: false
      t.string "command"
      t.string "configuration_key"
      t.string "state", default: "discovered", null: false
      t.datetime "verified_at"
      t.datetime "created_at", null: false
      t.datetime "updated_at", null: false
      t.uuid "enrollment_id"
      t.index [ "enrollment_id" ], name: "index_consumers_on_enrollment_id"
      t.index [ "library_id", "repository_id", "lockfile" ], name: "index_consumers_on_library_id_and_repository_id_and_lockfile", unique: true
      t.index [ "library_id" ], name: "index_consumers_on_library_id"
      t.index [ "repository_id" ], name: "index_consumers_on_repository_id"
    end

    create_table "compatibility_runs", id: :uuid, default: -> { "uuidv7()" } do |t|
      t.uuid "library_id", null: false
      t.integer "number", null: false
      t.string "base_sha", null: false
      t.string "head_sha", null: false
      t.string "merge_sha"
      t.bigint "check_id"
      t.string "status", default: "pending", null: false
      t.datetime "created_at", null: false
      t.datetime "updated_at", null: false
      t.bigint "advisory_check_id"
      t.boolean "fork", default: false, null: false
      t.datetime "approved_at"
      t.index [ "library_id", "number", "base_sha", "head_sha" ], name: "idx_on_library_id_number_base_sha_head_sha_671e616246", unique: true
      t.index [ "library_id" ], name: "index_compatibility_runs_on_library_id"
    end

    create_table "executions", id: :uuid, default: -> { "uuidv7()" } do |t|
      t.uuid "consumer_id"
      t.uuid "compatibility_run_id"
      t.string "configuration_key", null: false
      t.string "base_sha", null: false
      t.string "candidate_sha", null: false
      t.string "consumer_sha"
      t.string "command", null: false
      t.bigint "workflow_run_id"
      t.string "status", default: "pending", null: false
      t.string "reason"
      t.jsonb "evidence", default: {}, null: false
      t.datetime "created_at", null: false
      t.datetime "updated_at", null: false
      t.string "locked_version"
      t.integer "runner_seconds"
      t.datetime "finished_at"
      t.boolean "external", default: false, null: false
      t.index [ "compatibility_run_id", "consumer_id" ], name: "index_executions_on_compatibility_run_id_and_consumer_id", unique: true
      t.index [ "compatibility_run_id" ], name: "index_executions_on_compatibility_run_id"
      t.index [ "consumer_id" ], name: "index_executions_on_consumer_id"
    end

    create_enum "webhook_event", %w[installation installation_repositories installation_target repository push pull_request workflow_run github_app_authorization]

    create_table "webhook_deliveries", id: :uuid, default: -> { "uuidv7()" } do |t|
      t.string "delivery_id", null: false
      t.enum "event", enum_type: "webhook_event", null: false
      t.string "action"
      t.jsonb "payload", null: false
      t.datetime "processed_at"
      t.timestamps
      t.index [ "delivery_id" ], unique: true
      t.index [ "processed_at", "created_at" ]
    end

    add_foreign_key "compatibility_runs", "libraries"
    add_foreign_key "consumers", "enrollments"
    add_foreign_key "consumers", "libraries"
    add_foreign_key "consumers", "repositories"
    add_foreign_key "executions", "compatibility_runs"
    add_foreign_key "executions", "consumers", on_delete: :nullify
  end
end
