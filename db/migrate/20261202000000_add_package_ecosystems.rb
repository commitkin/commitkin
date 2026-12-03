class AddPackageEcosystems < ActiveRecord::Migration[8.1]
  def change
    add_column :libraries, :ecosystem, :string, null: false, default: "rubygems"
    add_column :consumers, :framework, :string
    add_column :consumers, :discovery_issue, :string
  end
end
