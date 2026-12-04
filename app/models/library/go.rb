class Library::Go < Library
  LOCKFILES = %w[go.mod].freeze
  MANIFEST = manifest_pattern("go.mod")

  validates :manifest_path, format: { with: MANIFEST }
  validate { errors.add(:manifest_path, :invalid_go_manifest) unless GoManifest.module_path?(name) }

  def register
    if MANIFEST.match?(manifest_path.to_s)
      self.name = repository.github_installation.with_rest_client do |api|
        manifest = manifest_contents(api, manifest_path)
        next unless manifest
        member = GoManifest.workspace_paths(manifest_path).any? do |workspace|
          begin
            contents = manifest_contents(api, workspace)
          rescue Octokit::NotFound
            next false
          end
          contents && GoManifest.new(contents).includes_module?(workspace, manifest_path)
        end
        GoManifest.new(manifest).name unless member
      end
      return super if name.present?
    end
    reject_manifest(:invalid_go_manifest)
  rescue *MALFORMED_MANIFEST
    reject_manifest(:invalid_go_manifest)
  end

  def match_lockfile(lock, **options)
    lock.match(name, **options)
  end

  def requires_minimum_version?
    true
  end
end
