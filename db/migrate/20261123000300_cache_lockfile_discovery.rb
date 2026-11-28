class CacheLockfileDiscovery < ActiveRecord::Migration[8.1]
  def change
    add_column :repositories, :discovery_sha, :string
    add_column :repositories, :discovery_libraries, :string
    add_column :repositories, :lockfile_digest, :string
  end
end
