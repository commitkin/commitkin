class RemoveManualCLITokens < ActiveRecord::Migration[8.1]
  def up
    safety_assured { remove_column :users, :cli_token_digest }
  end

  def down
    add_column :users, :cli_token_digest, :string
    add_index :users, :cli_token_digest, unique: true, where: "cli_token_digest IS NOT NULL"
  end
end
