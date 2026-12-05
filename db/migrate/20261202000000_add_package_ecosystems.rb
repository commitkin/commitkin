class AddPackageEcosystems < ActiveRecord::Migration[8.1]
  def change
    # Every library registered before this migration is a Ruby gem. New ones must choose.
    add_column :libraries, :ecosystem, :string, null: false, default: "rubygems"
    change_column_default :libraries, :ecosystem, from: "rubygems", to: nil
    # Deploys with this change don't keep code that reads gemspec_path running alongside it.
    safety_assured { rename_column :libraries, :gemspec_path, :manifest_path }
    add_column :consumers, :framework, :string
    add_column :consumers, :discovery_issue, :string
  end
end
