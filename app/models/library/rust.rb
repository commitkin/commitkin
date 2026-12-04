class Library::Rust < Library
  LOCKFILES = %w[Cargo.lock].freeze
  MANIFEST = manifest_pattern("Cargo.toml")

  validates :name, format: { with: CargoLockfile::NAME }
  validates :manifest_path, format: { with: MANIFEST }

  def register
    if MANIFEST.match?(manifest_path.to_s)
      self.name = repository.github_installation.with_rest_client do |api|
        contents = manifest_contents(api, manifest_path)
        next unless contents
        manifest = TomlRB.parse(contents)
        ancestors = CargoLockfile.ancestor_paths(manifest_path).filter_map do |path, relative|
          begin
            parent = manifest_contents(api, path)
          rescue Octokit::NotFound
            next
          end
          [ TomlRB.parse(parent), relative ] if parent
        end
        if CargoLockfile.workspace?(manifest, ancestors)
          errors.add(:manifest_path, :rust_workspace)
          next
        end
        manifest.dig("package", "name")
      end
      return super if CargoLockfile::NAME.match?(name.to_s)
      return false if errors.any?
    end
    reject_manifest(:invalid_cargo_manifest)
  rescue *MALFORMED_MANIFEST
    reject_manifest(:invalid_cargo_manifest)
  end

  def selects_version_per_side?
    true
  end
end
