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
    return false if !workspace || workspace.fetch("exclude", []).any? { workspace_glob?(it, relative) }
    workspace.fetch("members", []).any? { workspace_glob?(it, relative) }
  end
end

# == Schema Information
#
# Table name: libraries
# Database name: primary
#
#  id                            :uuid             not null, primary key
#  ecosystem                     :string           not null
#  manifest_path                 :string           not null
#  name                          :string           not null
#  public_discovery_refreshed_at :datetime
#  created_at                    :datetime         not null
#  updated_at                    :datetime         not null
#  repository_id                 :uuid             not null
#
# Indexes
#
#  index_libraries_on_repository_id  (repository_id) UNIQUE
#
# Foreign Keys
#
#  fk_rails_...  (repository_id => repositories.id)
#
