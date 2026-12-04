class AddPackageEcosystems < ActiveRecord::Migration[8.1]
  def change
    add_column :libraries, :ecosystem, :string, null: false
    # Deploys with this change don't keep code that reads gemspec_path running alongside it.
    safety_assured { rename_column :libraries, :gemspec_path, :manifest_path }
    add_column :consumers, :framework, :string
    add_column :consumers, :discovery_issue, :string
  end
end
