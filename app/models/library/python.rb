class Library::Python < Library
  LOCKFILES = { "uv.lock" => UvLockfile, "requirements.txt" => PipRequirements }.freeze
  MANIFEST = manifest_pattern("pyproject.toml")

  validates :name, format: { with: /\A#{PythonLockfile::NAME}\z/ }
  validates :manifest_path, format: { with: MANIFEST }

  def register
    return reject_manifest(:invalid) unless MANIFEST.match?(manifest_path.to_s)
    project = registrable_manifest { |manifest| manifest["project"] unless uv_workspace(manifest) }
    name = project["name"] if project
    return reject_manifest(:invalid_python_manifest) unless /\A#{PythonLockfile::NAME}\z/.match?(name)
    self.name = PythonLockfile.normalize(name)
    super
  rescue *MALFORMED_MANIFEST => exception
    reject_malformed_manifest(:invalid_python_manifest, exception)
  end

  def frameworks
    %w[pytest unittest]
  end

  def test_command?(args, framework)
    (framework == "pytest" && args.first == "pytest") || args.first(3) == [ "python", "-m", framework ]
  end

  private

  def parse_manifest(contents)
    TomlRB.parse(contents)
  end

  def uv_workspace(manifest)
    manifest.dig("tool", "uv", "workspace")
  end

  def workspace_includes?(parent, relative)
    workspace = uv_workspace(parent)
    return false if !workspace || workspace.fetch("exclude", []).any? { File.fnmatch?(it, relative, WORKSPACE_GLOB) }
    workspace.fetch("members", []).any? { File.fnmatch?(it.delete_suffix("/"), relative, WORKSPACE_GLOB) }
  end
end
