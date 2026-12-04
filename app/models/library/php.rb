class Library::Php < Library
  LOCKFILES = %w[composer.lock].freeze
  MANIFEST = manifest_pattern("composer.json")

  validates :name, format: { with: ComposerLockfile::NAME }
  validates :manifest_path, format: { with: MANIFEST }

  def register
    if MANIFEST.match?(manifest_path.to_s)
      manifest = repository.github_installation.with_rest_client { |api| read_manifest(api, manifest_path) }
      if manifest && manifest.fetch("type", "library") == "library" && ComposerLockfile::NAME.match?(manifest["name"])
        self.name = manifest["name"]
        return super
      end
    end
    reject_manifest(:invalid_composer_manifest)
  rescue *MALFORMED_MANIFEST
    reject_manifest(:invalid_composer_manifest)
  end

  def selects_version_per_side?
    true
  end
end
