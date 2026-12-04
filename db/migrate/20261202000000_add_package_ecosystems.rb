class AddPackageEcosystems < ActiveRecord::Migration[8.1]
  def change
    # Every library registered before this migration is a gem; new libraries must choose an ecosystem.
    add_column :libraries, :ecosystem, :string, null: false, default: "rubygems"
    change_column_default :libraries, :ecosystem, from: "rubygems", to: nil
    add_column :consumers, :framework, :string
    add_column :consumers, :discovery_issue, :string
  end
end
