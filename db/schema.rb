# This file is auto-generated from the current state of the database. Instead
# of editing this file, please use the migrations feature of Active Record to
# incrementally modify your database, and then regenerate this schema definition.
#
# This file is the source Rails uses to define your schema when running `bin/rails
# db:schema:load`. When creating a new database, `bin/rails db:schema:load` tends to
# be faster and is potentially less error prone than running all of your
# migrations from scratch. Old migrations may fail to apply correctly if those
# migrations use external dependencies or application code.
#
# It's strongly recommended that you check this file into your version control system.

ActiveRecord::Schema[8.1].define(version: 2027_01_01_180000) do
  # These are extensions that must be enabled in order to support this database
  enable_extension "pg_catalog.plpgsql"

  # Custom types defined in this database.
  # Note that some types may not work with other database engines. Be careful if changing database.
  create_enum "check_conclusion", ["success", "failure", "neutral", "cancelled"]
  create_enum "comparison_status", ["awaiting_merge", "awaiting_approval", "running", "completed", "conflict", "superseded"]
  create_enum "comparison_trigger", ["pull_request", "schedule", "manual", "comment"]
  create_enum "consumer_state", ["discovered", "verifying", "enabled", "setup_failed"]
  create_enum "execution_kind", ["verification", "comparison"]
  create_enum "execution_status", ["pending", "pass", "regression", "baseline_failure", "flaky", "incomplete", "observed_failure"]
  create_enum "github_account_kind", ["user", "organization"]
  create_enum "repository_visibility", ["public", "private"]
  create_enum "webhook_event", ["installation", "installation_repositories", "installation_target", "repository", "push", "pull_request", "workflow_run", "github_app_authorization", "issue_comment"]

  create_table "analytics_counters", id: :uuid, default: -> { "gen_random_uuid()" }, force: :cascade do |t|
    t.date "day", null: false
    t.string "metric", null: false
    t.string "referrer_category", default: "", null: false
    t.bigint "total", null: false
    t.boolean "exported", default: false, null: false
    t.index ["day", "metric", "referrer_category"], name: "idx_on_day_metric_referrer_category_347c023986", unique: true
  end

  create_table "cli_device_authorizations", id: :uuid, default: -> { "uuidv7()" }, force: :cascade do |t|
    t.uuid "user_id"
    t.string "device_name", null: false
    t.string "device_code_digest", null: false
    t.string "user_code_digest", null: false
    t.datetime "expires_at", null: false
    t.datetime "denied_at"
    t.datetime "created_at", null: false
    t.datetime "updated_at", null: false
    t.index ["device_code_digest"], name: "index_cli_device_authorizations_on_device_code_digest", unique: true
    t.index ["expires_at"], name: "index_cli_device_authorizations_on_expires_at"
    t.index ["user_code_digest"], name: "index_cli_device_authorizations_on_user_code_digest", unique: true
    t.index ["user_id"], name: "index_cli_device_authorizations_on_user_id"
  end

  create_table "cli_sessions", id: :uuid, default: -> { "uuidv7()" }, force: :cascade do |t|
    t.uuid "user_id", null: false
    t.string "device_name", null: false
    t.string "token_digest", null: false
    t.datetime "created_at", null: false
    t.datetime "updated_at", null: false
    t.index ["token_digest"], name: "index_cli_sessions_on_token_digest", unique: true
    t.index ["user_id"], name: "index_cli_sessions_on_user_id"
  end

  create_table "comparisons", id: :uuid, default: -> { "uuidv7()" }, force: :cascade do |t|
    t.uuid "library_id", null: false
    t.integer "number"
    t.string "base_sha", null: false
    t.string "head_sha", null: false
    t.string "merge_sha"
    t.boolean "fork", default: false, null: false
    t.enum "status", default: "awaiting_merge", null: false, enum_type: "comparison_status"
    t.enum "conclusion", enum_type: "check_conclusion"
    t.bigint "check_run_id"
    t.bigint "advisory_check_run_id"
    t.datetime "fork_approved_at"
    t.uuid "fork_approved_by_id"
    t.datetime "completed_at"
    t.datetime "created_at", null: false
    t.datetime "updated_at", null: false
    t.enum "trigger", default: "pull_request", null: false, enum_type: "comparison_trigger"
    t.string "ref"
    t.string "mode", default: "differential", null: false
    t.uuid "ecosystem_schedule_id"
    t.string "triggered_by_login"
    t.bigint "trigger_comment_id"
    t.bigint "summary_comment_id"
    t.string "rolldown_ref"
    t.index ["ecosystem_schedule_id"], name: "index_comparisons_on_ecosystem_schedule_id"
    t.index ["library_id", "created_at"], name: "index_comparisons_on_library_id_and_created_at"
    t.index ["library_id", "number", "base_sha", "head_sha"], name: "index_comparisons_on_pull_request_revision", unique: true, where: "((number IS NOT NULL) AND (trigger = 'pull_request'::comparison_trigger))"
    t.index ["library_id", "trigger_comment_id"], name: "index_comparisons_on_comment", unique: true, where: "(trigger = 'comment'::comparison_trigger)"
    t.check_constraint "(status = 'completed'::comparison_status) = (completed_at IS NOT NULL)", name: "comparisons_completed_at_matches_status"
    t.check_constraint "fork OR fork_approved_at IS NULL", name: "comparisons_approval_requires_fork"
  end

  create_table "consumers", id: :uuid, default: -> { "uuidv7()" }, force: :cascade do |t|
    t.uuid "library_id", null: false
    t.uuid "repository_id", null: false
    t.uuid "enrollment_id"
    t.string "lockfile", null: false
    t.string "locked_version", null: false
    t.boolean "direct"
    t.enum "state", default: "discovered", null: false, enum_type: "consumer_state"
    t.string "command", limit: 512
    t.uuid "configuration_key"
    t.datetime "verified_at"
    t.datetime "created_at", null: false
    t.datetime "updated_at", null: false
    t.string "framework"
    t.string "discovery_issue"
    t.index ["enrollment_id"], name: "index_consumers_on_enrollment_id"
    t.index ["library_id", "repository_id", "lockfile"], name: "index_consumers_on_library_id_and_repository_id_and_lockfile", unique: true
    t.index ["repository_id"], name: "index_consumers_on_repository_id"
    t.check_constraint "(configuration_key IS NULL) = (command IS NULL)", name: "consumers_command_matches_configuration"
    t.check_constraint "(state = 'discovered'::consumer_state) = (configuration_key IS NULL)", name: "consumers_configured_unless_discovered"
  end

  create_table "ecosystem_schedules", id: :uuid, default: -> { "uuidv7()" }, force: :cascade do |t|
    t.uuid "library_id", null: false
    t.string "name", null: false
    t.string "cron", null: false
    t.string "ref", default: "main", null: false
    t.string "mode", default: "single", null: false
    t.jsonb "suite_names", default: [], null: false
    t.boolean "enabled", default: true, null: false
    t.datetime "next_run_at"
    t.datetime "last_run_at"
    t.datetime "created_at", null: false
    t.datetime "updated_at", null: false
    t.string "rolldown_ref"
    t.index ["enabled", "next_run_at"], name: "index_ecosystem_schedules_on_enabled_and_next_run_at"
    t.index ["library_id", "name"], name: "index_ecosystem_schedules_on_library_id_and_name", unique: true
    t.index ["library_id"], name: "index_ecosystem_schedules_on_library_id"
  end

  create_table "ecosystem_suites", id: :uuid, default: -> { "uuidv7()" }, force: :cascade do |t|
    t.uuid "library_id", null: false
    t.string "name", null: false
    t.string "repository_full_name", null: false
    t.string "branch", default: "main", null: false
    t.string "runtime", default: "26", null: false
    t.string "package_manager"
    t.integer "timeout_minutes", default: 30, null: false
    t.boolean "enabled", default: true, null: false
    t.jsonb "browsers", default: [], null: false
    t.jsonb "config", default: {}, null: false
    t.string "last_status"
    t.integer "consecutive_failures", default: 0, null: false
    t.integer "flaky_count", default: 0, null: false
    t.datetime "last_run_at"
    t.datetime "created_at", null: false
    t.datetime "updated_at", null: false
    t.index ["library_id", "name"], name: "index_ecosystem_suites_on_library_id_and_name", unique: true
    t.index ["library_id"], name: "index_ecosystem_suites_on_library_id"
  end

  create_table "enrollments", id: :uuid, default: -> { "uuidv7()" }, force: :cascade do |t|
    t.bigint "producer_github_id", null: false
    t.uuid "producer_account_id", null: false
    t.string "producer_name", null: false
    t.bigint "consumer_github_id"
    t.uuid "consumer_account_id", null: false
    t.string "lockfile"
    t.boolean "allow_forks", default: false, null: false
    t.datetime "producer_approved_at"
    t.uuid "producer_approved_by_id"
    t.datetime "consumer_approved_at"
    t.uuid "consumer_approved_by_id"
    t.enum "consented_visibility", enum_type: "repository_visibility"
    t.datetime "created_at", null: false
    t.datetime "updated_at", null: false
    t.index ["consumer_account_id"], name: "index_enrollments_on_consumer_account_id"
    t.index ["consumer_github_id"], name: "index_enrollments_on_consumer_github_id"
    t.index ["id", "lockfile"], name: "index_enrollments_on_id_and_lockfile", unique: true
    t.index ["producer_account_id"], name: "index_enrollments_on_producer_account_id"
    t.index ["producer_github_id", "consumer_account_id"], name: "index_enrollments_on_owner_invitation", unique: true, where: "(consumer_github_id IS NULL)"
    t.index ["producer_github_id", "consumer_github_id"], name: "index_enrollments_on_producer_github_id_and_consumer_github_id", unique: true, where: "(consumer_github_id IS NOT NULL)"
    t.check_constraint "(consumer_approved_at IS NULL) = (consented_visibility IS NULL)", name: "enrollments_consent_records_visibility"
    t.check_constraint "consumer_approved_at IS NULL OR consumer_github_id IS NOT NULL AND lockfile IS NOT NULL", name: "enrollments_consent_names_app_and_lockfile"
    t.check_constraint "producer_account_id <> consumer_account_id", name: "enrollments_between_different_owners"
  end

  create_table "erasures", id: :uuid, default: -> { "uuidv7()" }, force: :cascade do |t|
    t.string "owner_key", null: false
    t.string "installation_key"
    t.uuid "user_record_id"
    t.uuid "account_record_id"
    t.bigint "installation_number"
    t.text "grant_token"
    t.datetime "completed_at"
    t.datetime "created_at", null: false
    t.datetime "updated_at", null: false
    t.index ["installation_key"], name: "index_erasures_on_installation_key", unique: true
    t.index ["owner_key"], name: "index_erasures_on_owner_key", unique: true, where: "(completed_at IS NULL)"
  end

  create_table "executions", id: :uuid, default: -> { "uuidv7()" }, force: :cascade do |t|
    t.enum "kind", null: false, enum_type: "execution_kind"
    t.uuid "consumer_id"
    t.uuid "comparison_id"
    t.boolean "advisory", default: false, null: false
    t.uuid "configuration_key", null: false
    t.string "command", null: false
    t.string "locked_version", null: false
    t.string "base_sha", null: false
    t.string "candidate_sha", null: false
    t.string "consumer_sha"
    t.bigint "workflow_run_id"
    t.string "runner_version"
    t.enum "status", default: "pending", null: false, enum_type: "execution_status"
    t.string "reason"
    t.jsonb "evidence", default: {}, null: false
    t.integer "runner_seconds"
    t.datetime "dispatched_at"
    t.datetime "started_at"
    t.datetime "heartbeat_at"
    t.datetime "finished_at"
    t.datetime "created_at", null: false
    t.datetime "updated_at", null: false
    t.uuid "ecosystem_suite_id"
    t.integer "attempt", default: 1, null: false
    t.string "execution_mode", default: "differential", null: false
    t.jsonb "substitution_evidence", default: {}, null: false
    t.string "verdict_detail"
    t.index ["comparison_id", "consumer_id", "attempt"], name: "index_executions_on_comparison_consumer_attempt", unique: true, where: "((comparison_id IS NOT NULL) AND (consumer_id IS NOT NULL))"
    t.index ["comparison_id", "ecosystem_suite_id", "attempt"], name: "index_executions_on_comparison_suite_attempt", unique: true, where: "((comparison_id IS NOT NULL) AND (ecosystem_suite_id IS NOT NULL))"
    t.index ["consumer_id", "created_at"], name: "index_executions_on_consumer_id_and_created_at"
    t.index ["created_at"], name: "index_executions_pending_on_created_at", where: "(status = 'pending'::execution_status)"
    t.index ["ecosystem_suite_id"], name: "index_executions_on_ecosystem_suite_id"
    t.index ["workflow_run_id"], name: "index_executions_on_workflow_run_id", unique: true, where: "(workflow_run_id IS NOT NULL)"
    t.check_constraint "(kind = 'comparison'::execution_kind) = (comparison_id IS NOT NULL)", name: "executions_comparison_matches_kind"
    t.check_constraint "(status = 'pending'::execution_status) = (finished_at IS NULL)", name: "executions_finished_unless_pending"
    t.check_constraint "kind = 'comparison'::execution_kind OR base_sha::text = candidate_sha::text", name: "executions_verification_tests_one_revision"
  end

  create_table "github_accounts", id: :uuid, default: -> { "uuidv7()" }, force: :cascade do |t|
    t.bigint "github_id", null: false
    t.string "login", null: false
    t.enum "kind", null: false, enum_type: "github_account_kind"
    t.datetime "created_at", null: false
    t.datetime "updated_at", null: false
    t.index "lower((login)::text)", name: "index_github_accounts_on_lower_login"
    t.index ["github_id"], name: "index_github_accounts_on_github_id", unique: true
  end

  create_table "github_installations", id: :uuid, default: -> { "uuidv7()" }, force: :cascade do |t|
    t.bigint "github_id", null: false
    t.uuid "account_id", null: false
    t.datetime "suspended_at"
    t.datetime "created_at", null: false
    t.datetime "updated_at", null: false
    t.index ["account_id"], name: "index_github_installations_on_account_id", unique: true
    t.index ["github_id"], name: "index_github_installations_on_github_id", unique: true
  end

  create_table "libraries", id: :uuid, default: -> { "uuidv7()" }, force: :cascade do |t|
    t.uuid "repository_id", null: false
    t.string "name", null: false
    t.string "manifest_path", null: false
    t.datetime "created_at", null: false
    t.datetime "updated_at", null: false
    t.string "ecosystem", null: false
    t.datetime "public_discovery_refreshed_at"
    t.index ["repository_id"], name: "index_libraries_on_repository_id", unique: true
  end

  create_table "lockfile_scans", id: :uuid, default: -> { "uuidv7()" }, force: :cascade do |t|
    t.uuid "repository_id", null: false
    t.string "revision", null: false
    t.string "scope_digest", null: false
    t.string "lockfiles_digest", null: false
    t.datetime "created_at", null: false
    t.datetime "updated_at", null: false
    t.index ["repository_id"], name: "index_lockfile_scans_on_repository_id", unique: true
  end

  create_table "mcp_connections", id: :uuid, default: -> { "uuidv7()" }, force: :cascade do |t|
    t.uuid "user_id", null: false
    t.uuid "application_id", null: false
    t.string "name"
    t.datetime "last_used_at"
    t.index ["application_id"], name: "index_mcp_connections_on_application_id"
    t.index ["user_id", "application_id"], name: "index_mcp_connections_on_user_id_and_application_id", unique: true
  end

  create_table "notification_channels", id: :uuid, default: -> { "uuidv7()" }, force: :cascade do |t|
    t.uuid "library_id", null: false
    t.string "kind", default: "discord", null: false
    t.string "name", null: false
    t.text "webhook_url", null: false
    t.jsonb "events", default: ["completed"], null: false
    t.boolean "enabled", default: true, null: false
    t.datetime "last_notified_at"
    t.string "last_error"
    t.datetime "created_at", null: false
    t.datetime "updated_at", null: false
    t.index ["library_id", "name"], name: "index_notification_channels_on_library_id_and_name", unique: true
    t.index ["library_id"], name: "index_notification_channels_on_library_id"
  end

  create_table "oauth_access_grants", id: :uuid, default: -> { "uuidv7()" }, force: :cascade do |t|
    t.uuid "resource_owner_id", null: false
    t.uuid "application_id", null: false
    t.string "token", null: false
    t.string "resource", null: false
    t.integer "expires_in", null: false
    t.string "scopes", null: false
    t.datetime "created_at", null: false
    t.datetime "revoked_at"
    t.string "redirect_uri", null: false
    t.string "code_challenge", null: false
    t.string "code_challenge_method", null: false
    t.index ["application_id"], name: "index_oauth_access_grants_on_application_id"
    t.index ["resource_owner_id"], name: "index_oauth_access_grants_on_resource_owner_id"
    t.index ["token"], name: "index_oauth_access_grants_on_token", unique: true
  end

  create_table "oauth_access_tokens", id: :uuid, default: -> { "uuidv7()" }, force: :cascade do |t|
    t.uuid "resource_owner_id", null: false
    t.uuid "application_id", null: false
    t.string "token", null: false
    t.string "resource", null: false
    t.integer "expires_in", null: false
    t.string "scopes", null: false
    t.datetime "created_at", null: false
    t.datetime "revoked_at"
    t.string "refresh_token", null: false
    t.index ["application_id"], name: "index_oauth_access_tokens_on_application_id"
    t.index ["refresh_token"], name: "index_oauth_access_tokens_on_refresh_token", unique: true
    t.index ["resource_owner_id"], name: "index_oauth_access_tokens_on_resource_owner_id"
    t.index ["token"], name: "index_oauth_access_tokens_on_token", unique: true
  end

  create_table "oauth_applications", id: :uuid, default: -> { "uuidv7()" }, force: :cascade do |t|
    t.string "name", null: false
    t.string "uid", null: false
    t.string "secret"
    t.string "redirect_uri", null: false
    t.string "scopes", null: false
    t.boolean "confidential", null: false
    t.datetime "created_at", null: false
    t.datetime "updated_at", null: false
    t.index ["uid"], name: "index_oauth_applications_on_uid", unique: true
  end

  create_table "pending_first_check_counts", primary_key: "library_id", id: :uuid, default: nil, force: :cascade do |t|
  end

  create_table "public_consumer_suggestions", id: :uuid, default: -> { "uuidv7()" }, force: :cascade do |t|
    t.uuid "library_id", null: false
    t.string "repository_full_name", null: false
    t.string "canonical_module", null: false
    t.string "module_version"
    t.string "discovery_source", default: "automatic", null: false
    t.string "vanity_source"
    t.integer "stars", default: 0, null: false
    t.integer "dependents_count", default: 0, null: false
    t.integer "requires_count", default: 0, null: false
    t.integer "linked_tests_count", default: 0, null: false
    t.integer "admission_rank", default: 1, null: false
    t.float "diversity_score", default: 0.0, null: false
    t.integer "new_symbols_count", default: 0, null: false
    t.jsonb "symbols", default: [], null: false
    t.jsonb "reasons", default: [], null: false
    t.jsonb "matched_gap_symbols", default: [], null: false
    t.datetime "discovered_at", null: false
    t.datetime "dismissed_at"
    t.datetime "created_at", null: false
    t.datetime "updated_at", null: false
    t.index ["library_id", "admission_rank"], name: "idx_on_library_id_admission_rank_16a5518797"
    t.index ["library_id", "repository_full_name"], name: "idx_on_library_id_repository_full_name_6d1d945d5f", unique: true
    t.check_constraint "admission_rank > 0", name: "public_consumer_suggestions_positive_rank"
    t.check_constraint "discovery_source::text = ANY (ARRAY['automatic'::character varying, 'symbol_gap'::character varying]::text[])", name: "public_consumer_suggestions_discovery_source"
  end

  create_table "repositories", id: :uuid, default: -> { "uuidv7()" }, force: :cascade do |t|
    t.uuid "github_installation_id", null: false
    t.bigint "github_id", null: false
    t.string "name", null: false
    t.string "default_branch"
    t.boolean "private", default: false, null: false
    t.boolean "archived", default: false, null: false
    t.datetime "created_at", null: false
    t.datetime "updated_at", null: false
    t.index ["github_id"], name: "index_repositories_on_github_id", unique: true
    t.index ["github_installation_id"], name: "index_repositories_on_github_installation_id"
  end

  create_table "sessions", id: :uuid, default: -> { "uuidv7()" }, force: :cascade do |t|
    t.uuid "user_id", null: false
    t.string "ip_address"
    t.string "user_agent"
    t.datetime "created_at", null: false
    t.datetime "updated_at", null: false
    t.datetime "erasure_verified_at"
    t.index ["user_id"], name: "index_sessions_on_user_id"
  end

  create_table "setup_recipe_dependencies", id: :uuid, default: -> { "uuidv7()" }, force: :cascade do |t|
    t.uuid "setup_recipe_id", null: false
    t.string "ecosystem", null: false
    t.string "upstream_package", null: false
    t.datetime "created_at", null: false
    t.datetime "updated_at", null: false
    t.index ["ecosystem", "upstream_package"], name: "index_setup_recipe_dependencies_on_ecosystem_and_package"
    t.index ["setup_recipe_id", "upstream_package"], name: "index_setup_recipe_dependencies_on_recipe_and_package", unique: true
    t.check_constraint "ecosystem::text = ANY (ARRAY['npm'::character varying, 'python'::character varying, 'go'::character varying, 'rust'::character varying, 'ruby'::character varying]::text[])", name: "setup_recipe_dependencies_ecosystem"
  end

  create_table "setup_recipes", id: :uuid, default: -> { "uuidv7()" }, force: :cascade do |t|
    t.string "schema_version", default: "commitkin.setup_recipe.v1", null: false
    t.string "ecosystem", null: false
    t.string "consumer_repo", null: false
    t.string "pinned_sha", null: false
    t.string "base_image", null: false
    t.jsonb "apt_packages", default: [], null: false
    t.jsonb "env", default: {}, null: false
    t.jsonb "setup_cmds", default: [], null: false
    t.string "test_cmd", null: false
    t.jsonb "green_tests", default: [], null: false
    t.jsonb "swap_hooks", default: {}, null: false
    t.string "immutability_sha256", null: false
    t.string "admitted_via", null: false
    t.integer "base_pass_count", null: false
    t.float "median_runtime_s", null: false
    t.datetime "verified_at", null: false
    t.datetime "created_at", null: false
    t.datetime "updated_at", null: false
    t.index "ecosystem, lower((consumer_repo)::text), pinned_sha", name: "index_setup_recipes_on_ecosystem_repo_and_sha", unique: true
    t.index "ecosystem, lower((consumer_repo)::text), verified_at DESC", name: "index_setup_recipes_on_ecosystem_lower_repo_verified_at"
    t.index ["ecosystem", "verified_at"], name: "index_setup_recipes_on_ecosystem_and_verified_at"
    t.check_constraint "admitted_via::text = ANY (ARRAY['deterministic'::character varying, 'quarantine'::character varying, 'micro_slice'::character varying, 'ai_turn_1'::character varying, 'ai_turn_2'::character varying, 'ai_turn_3'::character varying, 'manual'::character varying]::text[])", name: "setup_recipes_admitted_via"
    t.check_constraint "base_pass_count > 0", name: "setup_recipes_positive_pass_count"
    t.check_constraint "ecosystem::text = ANY (ARRAY['npm'::character varying, 'python'::character varying, 'go'::character varying, 'rust'::character varying, 'ruby'::character varying]::text[])", name: "setup_recipes_ecosystem"
    t.check_constraint "median_runtime_s >= 0::double precision", name: "setup_recipes_non_negative_runtime"
    t.check_constraint "schema_version::text = 'commitkin.setup_recipe.v1'::text", name: "setup_recipes_schema_version"
  end

  create_table "users", id: :uuid, default: -> { "uuidv7()" }, force: :cascade do |t|
    t.bigint "github_id", null: false
    t.string "login", null: false
    t.string "name"
    t.string "avatar_url"
    t.text "github_access_token"
    t.text "github_refresh_token"
    t.datetime "github_token_expires_at"
    t.datetime "created_at", null: false
    t.datetime "updated_at", null: false
    t.index ["github_id"], name: "index_users_on_github_id", unique: true
  end

  create_table "webhook_deliveries", id: :uuid, default: -> { "uuidv7()" }, force: :cascade do |t|
    t.string "delivery_id", null: false
    t.enum "event", null: false, enum_type: "webhook_event"
    t.string "action"
    t.jsonb "payload", null: false
    t.datetime "processed_at"
    t.datetime "created_at", null: false
    t.datetime "updated_at", null: false
    t.index ["delivery_id"], name: "index_webhook_deliveries_on_delivery_id", unique: true
    t.index ["processed_at", "created_at"], name: "index_webhook_deliveries_on_processed_at_and_created_at"
  end

  add_foreign_key "cli_device_authorizations", "users", on_delete: :cascade
  add_foreign_key "cli_sessions", "users", on_delete: :cascade
  add_foreign_key "comparisons", "ecosystem_schedules", on_delete: :nullify
  add_foreign_key "comparisons", "libraries"
  add_foreign_key "comparisons", "users", column: "fork_approved_by_id", on_delete: :nullify
  add_foreign_key "consumers", "enrollments", column: ["enrollment_id", "lockfile"], primary_key: ["id", "lockfile"]
  add_foreign_key "consumers", "libraries"
  add_foreign_key "consumers", "repositories"
  add_foreign_key "ecosystem_schedules", "libraries"
  add_foreign_key "ecosystem_suites", "libraries"
  add_foreign_key "enrollments", "github_accounts", column: "consumer_account_id"
  add_foreign_key "enrollments", "github_accounts", column: "producer_account_id"
  add_foreign_key "enrollments", "users", column: "consumer_approved_by_id", on_delete: :nullify
  add_foreign_key "enrollments", "users", column: "producer_approved_by_id", on_delete: :nullify
  add_foreign_key "executions", "comparisons", on_delete: :cascade
  add_foreign_key "executions", "consumers", on_delete: :nullify
  add_foreign_key "executions", "ecosystem_suites", on_delete: :nullify
  add_foreign_key "github_installations", "github_accounts", column: "account_id"
  add_foreign_key "libraries", "repositories"
  add_foreign_key "lockfile_scans", "repositories", on_delete: :cascade
  add_foreign_key "mcp_connections", "oauth_applications", column: "application_id", on_delete: :cascade
  add_foreign_key "mcp_connections", "users", on_delete: :cascade
  add_foreign_key "notification_channels", "libraries"
  add_foreign_key "oauth_access_grants", "oauth_applications", column: "application_id", on_delete: :cascade
  add_foreign_key "oauth_access_grants", "users", column: "resource_owner_id", on_delete: :cascade
  add_foreign_key "oauth_access_tokens", "oauth_applications", column: "application_id", on_delete: :cascade
  add_foreign_key "oauth_access_tokens", "users", column: "resource_owner_id", on_delete: :cascade
  add_foreign_key "pending_first_check_counts", "libraries", on_delete: :cascade
  add_foreign_key "public_consumer_suggestions", "libraries", on_delete: :cascade
  add_foreign_key "repositories", "github_installations"
  add_foreign_key "sessions", "users", on_delete: :cascade
  add_foreign_key "setup_recipe_dependencies", "setup_recipes", on_delete: :cascade
end
