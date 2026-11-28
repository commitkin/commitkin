class LinkConsumersToEnrollments < ActiveRecord::Migration[8.1]
  disable_ddl_transaction!

  def change
    add_index :consumers, :enrollment_id, algorithm: :concurrently
    add_foreign_key :consumers, :enrollments, validate: false
    up_only { validate_foreign_key :consumers, :enrollments }
  end
end
