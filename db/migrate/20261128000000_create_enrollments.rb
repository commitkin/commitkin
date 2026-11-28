class CreateEnrollments < ActiveRecord::Migration[8.1]
  def change
    create_table :enrollments, id: :uuid do |t|
      t.bigint :producer_github_id, null: false
      t.bigint :producer_owner_id, null: false
      t.string :producer_name, null: false
      t.bigint :consumer_owner_id, null: false
      t.string :consumer_owner_login, null: false
      t.bigint :consumer_github_id
      t.boolean :producer_approved, null: false, default: false
      t.boolean :consented_private
      t.string :lockfile
      t.boolean :allow_forks, null: false, default: false
      t.timestamps
      t.index [ :producer_github_id, :consumer_github_id ], unique: true
      t.index [ :producer_github_id, :consumer_owner_id ], unique: true, where: "consumer_github_id IS NULL"
    end

    add_column :consumers, :enrollment_id, :uuid
    add_column :executions, :external, :boolean, default: false, null: false
    add_column :compatibility_runs, :advisory_check_id, :bigint
    add_column :compatibility_runs, :fork, :boolean, default: false, null: false
    add_column :compatibility_runs, :approved_at, :datetime
  end
end
