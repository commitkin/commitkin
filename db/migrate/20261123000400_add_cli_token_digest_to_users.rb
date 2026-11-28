class AddCliTokenDigestToUsers < ActiveRecord::Migration[8.1]
  def change
    add_column :users, :cli_token_digest, :string
  end
end
