require "base64"
require "pathname"

class Library < ApplicationRecord
  belongs_to :repository
  has_many :consumers, dependent: :destroy
  has_many :comparisons, dependent: :destroy
  validates :repository_id, uniqueness: true
  alias_attribute :manifest_path, :gemspec_path
  LOCKFILES = { "rubygems" => %w[Gemfile.lock], "npm" => %w[package-lock.json], "python" => %w[uv.lock requirements.txt],
                "go" => %w[go.mod], "rust" => %w[Cargo.lock], "php" => %w[composer.lock] }.freeze
  LOCKFILE_PATH = %r{\A(?:[\w.-]+/)*#{Regexp.union(LOCKFILES.values.flatten)}\z}
  enum :ecosystem, LOCKFILES.keys.index_by(&:itself), validate: true
  # Where each ecosystem's manifest usually sits; a gemspec is named after the gem.
  DEFAULT_MANIFESTS = { "npm" => "package.json", "python" => "pyproject.toml", "go" => "go.mod", "rust" => "Cargo.toml", "php" => "composer.json" }.freeze
  NPM_NAME = %r{\A(?:@[a-z0-9][a-z0-9._-]*/)?[a-z0-9][a-z0-9._-]*\z}
  validates :name, length: { maximum: 214 }, format: { with: NPM_NAME }, if: :npm?
  NPM_MANIFEST = %r{\A(?:(?!\.{1,2}/)[\w.-]+/)*package\.json\z}
  validates :manifest_path, format: { with: NPM_MANIFEST }, if: :npm?
  COMPOSER_MANIFEST = %r{\A(?:(?!\.{1,2}/)[\w.-]+/)*composer\.json\z}
  validates :manifest_path, format: { with: COMPOSER_MANIFEST }, if: :php?
  validates :name, format: { with: ComposerLockfile::NAME }, if: :php?
  CARGO_MANIFEST = %r{\A(?:(?!\.{1,2}/)[\w.-]+/)*Cargo\.toml\z}
  validates :manifest_path, format: { with: CARGO_MANIFEST }, if: :rust?
  validates :name, format: { with: CargoLockfile::NAME }, if: :rust?
  GO_MANIFEST = %r{\A(?:(?!\.{1,2}/)[\w.-]+/)*go\.mod\z}
  validates :manifest_path, format: { with: GO_MANIFEST }, if: :go?
  validate :go_module_name, if: :go?
  PYTHON_MANIFEST = %r{\A(?:(?!\.{1,2}/)[\w.-]+/)*pyproject\.toml\z}
  validates :manifest_path, format: { with: PYTHON_MANIFEST }, if: :python?
  validates :name, format: { with: /\A#{PythonLockfile::NAME}\z/ }, if: :python?
  validates :name, if: :rubygems?, format: { with: /\A[a-zA-Z0-9][a-zA-Z0-9_.-]*\z/ }
  validates :manifest_path, if: :rubygems?, format: { with: %r{\A(?:[\w-]+/)*[\w.-]+\.gemspec\z} }

  def register
    case ecosystem
    when "npm" then register_npm_package
    when "python" then register_python_package
    when "go" then register_go_module
    when "rust" then register_crate
    when "php" then register_composer_package
    else save
    end
  end

  def runner_package
    fields = { ecosystem:, package: name, manifest: manifest_path }
    fields.merge!(gem: name, gemspec: manifest_path) if rubygems?
    fields
  end

  def lockfile_names
    LOCKFILES.fetch(ecosystem)
  end

  # The runner workflow reads Ruby settings as CK_* and every other ecosystem's as CK_<ECOSYSTEM>_*.
  def workflow_variable(name)
    rubygems? ? name : name.sub("CK_", "CK_#{ecosystem.upcase}_")
  end

  # The runner reports which version the package manager selected only for these ecosystems.
  def reports_selected_version?
    go? || rust? || php?
  end

  # Verified and discovered consumer counts for each library, in one query.
  def self.coverage(libraries)
    Consumer.where(library: libraries).group(:library_id)
      .pluck(:library_id, Arel.sql("COUNT(*) FILTER (WHERE consumers.state = 'enabled')"), Arel.sql("COUNT(*)"))
      .to_h { |id, verified, found| [ id, { verified:, found: } ] }
  end

  # Whether each setup step is done: the App reaches another repository, a lockfile there uses
  # the gem, and a consumer's test command has been verified.
  def setup_checklist
    { install: repository.github_installation.repositories.active.where.not(id: repository_id).exists?,
      discover: consumers.exists?, verify: consumers.enabled.exists? }
  end

  def discover
    repository.github_installation.repositories.active.find_each { |repo| DiscoveryJob.perform_later(repo) }
  end

  # Enabled consumers whose authorization still holds; a fork PR runs only where the app allows forks.
  def eligible_consumers(fork:)
    authorized = consumers.enabled.authorized.includes(:repository, :enrollment).to_a
    fork ? authorized.select { it.enrollment&.allow_forks? } : authorized
  end

  def verified_consumers_visible_to(repositories)
    verified = consumers.enabled.authorized
    public_apps = verified.where.not(enrollment_id: nil).where(repository: Repository.active.where(private: false))
    verified.where(repository: repositories.select(:id)).or(public_apps)
      .includes(:enrollment, repository: { github_installation: :account }).order(:repository_id, :lockfile)
      .select { |consumer| !consumer.enrollment_id? || consumer.repository.github_visibility_matches? }
  end

  private

  def python_workspace(manifest)
    tool = manifest["tool"]
    uv = tool["uv"] if tool.is_a?(Hash)
    workspace = uv["workspace"] if uv.is_a?(Hash)
    workspace if workspace.is_a?(Hash)
  end

  def go_module_name
    errors.add(:manifest_path, :invalid_go_manifest) unless GoManifest.module_path?(name)
  end

  def register_npm_package
    return reject_manifest(:invalid) unless NPM_MANIFEST.match?(manifest_path.to_s)
    package = registrable_manifest { |manifest| manifest unless manifest.key?("workspaces") }
    name = package["name"] if package
    return reject_manifest(:invalid_npm_manifest) unless name.is_a?(String) && NPM_NAME.match?(name) && name.size <= 214
    self.name = name
    save
  rescue JSON::ParserError, Octokit::NotFound
    reject_manifest(:invalid_npm_manifest)
  end

  def register_python_package
    return reject_manifest(:invalid) unless PYTHON_MANIFEST.match?(manifest_path.to_s)
    project = registrable_manifest { |manifest| manifest["project"] unless python_workspace(manifest) }
    name = project["name"] if project.is_a?(Hash)
    return reject_manifest(:invalid_python_manifest) unless name.is_a?(String) && /\A#{PythonLockfile::NAME}\z/.match?(name)
    self.name = PythonLockfile.normalize(name)
    save
  rescue TomlRB::Error, Octokit::NotFound
    reject_manifest(:invalid_python_manifest)
  end

  # The block picks the package entry from the parsed manifest, or nil for a workspace root.
  # A member of a workspace declared in a parent directory is not registrable either.
  def registrable_manifest
    repository.github_installation.with_rest_client do |api|
      manifest = read_manifest(api, manifest_path)
      next unless manifest.is_a?(Hash)
      entry = yield manifest
      entry unless entry.nil? || workspace_member?(api)
    end
  end

  def reject_manifest(error)
    errors.add(:manifest_path, error)
    false
  end

  def register_composer_package
    if COMPOSER_MANIFEST.match?(manifest_path.to_s)
      manifest = repository.github_installation.with_rest_client { |api| read_manifest(api, manifest_path) }
      if manifest.is_a?(Hash) && manifest.fetch("type", "library") == "library" && ComposerLockfile::NAME.match?(manifest["name"].to_s)
        self.name = manifest.fetch("name")
        return save
      end
    end
    reject_manifest(:invalid_composer_manifest)
  rescue JSON::ParserError, Octokit::NotFound
    reject_manifest(:invalid_composer_manifest)
  end

  def register_crate
    if CARGO_MANIFEST.match?(manifest_path.to_s)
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
      return save if CargoLockfile::NAME.match?(name.to_s)
      return false if errors.any?
    end
    reject_manifest(:invalid_cargo_manifest)
  rescue TomlRB::Error, Octokit::NotFound
    reject_manifest(:invalid_cargo_manifest)
  end

  def register_go_module
    if GO_MANIFEST.match?(manifest_path.to_s)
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
      return save if name.present?
    end
    reject_manifest(:invalid_go_manifest)
  rescue Octokit::NotFound, GoManifest::Invalid
    reject_manifest(:invalid_go_manifest)
  end

  def manifest_contents(api, path)
    file = api.contents(repository.full_name, path:, ref: repository.default_branch)
    return unless file.respond_to?(:content) && file.type == "file" && file.content.is_a?(String)
    Base64.decode64(file.content)
  end

  def read_manifest(api, path)
    contents = manifest_contents(api, path)
    return unless contents
    python? ? TomlRB.parse(contents) : JSON.parse(contents)
  end

  def workspace_member?(api)
    directory = Pathname.new(manifest_path).dirname
    return false if directory.to_s == "."
    (directory.ascend.drop(1) + [ Pathname.new(".") ]).any? do |ancestor|
      begin
        parent = read_manifest(api, ancestor.join(File.basename(manifest_path)).cleanpath.to_s)
      rescue Octokit::NotFound
        next false
      end
      next false unless parent.is_a?(Hash)
      relative = directory.relative_path_from(ancestor).to_s
      workspace = python_workspace(parent) if python?
      flags = File::FNM_PATHNAME | File::FNM_EXTGLOB
      next false if workspace && Array(workspace["exclude"]).any? { |glob| glob.is_a?(String) && File.fnmatch?(glob, relative, flags) }
      globs = python? ? workspace&.fetch("members", []) : parent["workspaces"]
      globs = globs["packages"] if globs.is_a?(Hash)
      Array(globs).any? do |glob|
        glob.is_a?(String) && File.fnmatch?(glob.delete_suffix("/"), relative, flags)
      end
    end
  end
end

# == Schema Information
#
# Table name: libraries
# Database name: primary
#
#  id            :uuid             not null, primary key
#  ecosystem     :string           not null
#  gemspec_path  :string           not null
#  name          :string           not null
#  created_at    :datetime         not null
#  updated_at    :datetime         not null
#  repository_id :uuid             not null
#
# Indexes
#
#  index_libraries_on_repository_id  (repository_id) UNIQUE
#
# Foreign Keys
#
#  fk_rails_...  (repository_id => repositories.id)
#
