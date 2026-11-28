class IndexUsersByCliToken < ActiveRecord::Migration[8.1]
  disable_ddl_transaction!

  def change
    add_index :users, :cli_token_digest, unique: true, where: "cli_token_digest IS NOT NULL", algorithm: :concurrently
  end
end
