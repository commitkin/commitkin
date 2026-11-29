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

    create_enum "consumer_state", %w[discovered verifying enabled setup_failed]

    create_table "consumers", id: :uuid, default: -> { "uuidv7()" } do |t|
      t.references "library", type: :uuid, null: false, foreign_key: true, index: false
      t.references "repository", type: :uuid, null: false, foreign_key: true
      t.references "enrollment", type: :uuid, foreign_key: true
      t.string "lockfile", null: false
      t.string "locked_version", null: false
      t.boolean "direct", null: false
      t.enum "state", enum_type: "consumer_state", default: "discovered", null: false
      t.string "command", limit: 512
      t.uuid "configuration_key"
      t.datetime "verified_at"
      t.timestamps
      t.index [ "library_id", "repository_id", "lockfile" ], unique: true
      t.check_constraint "(state = 'discovered') = (configuration_key IS NULL)", name: "consumers_configured_unless_discovered"
      t.check_constraint "(configuration_key IS NULL) = (command IS NULL)", name: "consumers_command_matches_configuration"
    end

    create_enum "comparison_status", %w[awaiting_merge awaiting_approval running completed conflict superseded]
    create_enum "check_conclusion", %w[success failure neutral cancelled]

    create_table "comparisons", id: :uuid, default: -> { "uuidv7()" } do |t|
      t.references "library", type: :uuid, null: false, foreign_key: true, index: false
      t.integer "number", null: false
      t.string "base_sha", null: false
      t.string "head_sha", null: false
      t.string "merge_sha"
      t.boolean "fork", default: false, null: false
      t.enum "status", enum_type: "comparison_status", default: "awaiting_merge", null: false
      t.enum "conclusion", enum_type: "check_conclusion"
      t.bigint "check_run_id"
      t.bigint "advisory_check_run_id"
      t.datetime "fork_approved_at"
      t.references "fork_approved_by", type: :uuid, foreign_key: { to_table: "users", on_delete: :nullify }, index: false
      t.datetime "completed_at"
      t.timestamps
      t.index [ "library_id", "number", "base_sha", "head_sha" ], unique: true, name: "index_comparisons_on_revision"
      t.index [ "library_id", "created_at" ]
      t.check_constraint "fork OR fork_approved_at IS NULL", name: "comparisons_approval_requires_fork"
      t.check_constraint "(status = 'completed') = (completed_at IS NOT NULL)", name: "comparisons_completed_at_matches_status"
    end

    create_enum "execution_kind", %w[verification comparison]
    create_enum "execution_status", %w[pending pass regression baseline_failure flaky incomplete]

    create_table "executions", id: :uuid, default: -> { "uuidv7()" } do |t|
      t.enum "kind", enum_type: "execution_kind", null: false
      t.references "consumer", type: :uuid, foreign_key: { on_delete: :nullify }, index: false
      t.references "comparison", type: :uuid, foreign_key: { on_delete: :cascade }, index: false
      t.boolean "advisory", default: false, null: false
      t.uuid "configuration_key", null: false
      t.string "command", null: false
      t.string "locked_version", null: false
      t.string "base_sha", null: false
      t.string "candidate_sha", null: false
      t.string "consumer_sha"
      t.bigint "workflow_run_id"
      t.string "runner_version"
      t.enum "status", enum_type: "execution_status", default: "pending", null: false
      t.string "reason"
      t.jsonb "evidence", default: {}, null: false
      t.integer "runner_seconds"
      t.datetime "dispatched_at"
      t.datetime "started_at"
      t.datetime "heartbeat_at"
      t.datetime "finished_at"
      t.timestamps
      t.index [ "comparison_id", "consumer_id" ], unique: true, where: "(comparison_id IS NOT NULL)"
      t.index [ "consumer_id", "created_at" ]
      t.index [ "workflow_run_id" ], unique: true, where: "(workflow_run_id IS NOT NULL)"
      t.index [ "created_at" ], where: "(status = 'pending')", name: "index_executions_pending_on_created_at"
      t.check_constraint "(kind = 'comparison') = (comparison_id IS NOT NULL)", name: "executions_comparison_matches_kind"
      t.check_constraint "(status = 'pending') = (finished_at IS NULL)", name: "executions_finished_unless_pending"
      t.check_constraint "kind = 'comparison' OR base_sha = candidate_sha", name: "executions_verification_tests_one_revision"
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
  end
end
