class Library::Go < Library
  LOCKFILES = { "go.mod" => GoManifest }.freeze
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
  rescue *MALFORMED_MANIFEST => exception
    reject_malformed_manifest(:invalid_go_manifest, exception)
  end

  def test_command?(args, _framework)
    return false unless args.shift(2) == %w[go test]
    until args.empty?
      arg = args.shift
      case arg
      when /\A-(?:v|race|short)(?:=(?:true|false))?\z/
      when /\A-(?:run|tags|timeout)(?:=(.*))?\z/
        value = Regexp.last_match(1) || args.shift
        return false if value.blank? || value.start_with?("-")
      else
        return false unless arg.match?(%r{\A(?:\.|\./[\w./~-]+|\w[\w./~-]*)\z}) &&
          arg.split("/").exclude?("..") && %w[all std cmd].exclude?(arg)
      end
    end
    true
  end

  def requires_minimum_version?
    true
  end

  # Dispatch direct Go consumers ahead of indirect ones while keeping every eligible consumer.
  def dispatch_order(eligible)
    eligible.sort_by do |consumer|
      [ consumer.direct? ? 0 : 1, consumer.enrollment_id? ? 1 : 0, consumer.repository.name.downcase, consumer.repository_id, consumer.lockfile ]
    end
  end
end
