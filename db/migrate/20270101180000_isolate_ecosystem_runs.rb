class IsolateEcosystemRuns < ActiveRecord::Migration[8.1]
  disable_ddl_transaction!

  def up
    add_column :ecosystem_schedules, :rolldown_ref, :string
    add_column :comparisons, :rolldown_ref, :string
    add_enum_value :execution_status, "observed_failure", if_not_exists: true
    add_index :comparisons, [ :library_id, :number, :base_sha, :head_sha ], unique: true,
      name: :index_comparisons_on_pull_request_revision, where: "number IS NOT NULL AND trigger = 'pull_request'", algorithm: :concurrently
    add_index :comparisons, [ :library_id, :trigger_comment_id ], unique: true,
      name: :index_comparisons_on_comment, where: "trigger = 'comment'", algorithm: :concurrently
    remove_index :comparisons, name: :index_comparisons_on_revision, algorithm: :concurrently
  end
end
