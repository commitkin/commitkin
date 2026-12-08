class AddSessionErasureVerification < ActiveRecord::Migration[8.1]
  def change
    add_column :sessions, :erasure_verified_at, :datetime
  end
end
