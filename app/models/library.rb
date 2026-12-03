require "base64"
require "pathname"

class Library < ApplicationRecord
  belongs_to :repository
  has_many :consumers, dependent: :destroy
  has_many :comparisons, dependent: :destroy
  validates :repository_id, uniqueness: true
  alias_attribute :manifest_path, :gemspec_path
  enum :ecosystem, %w[rubygems npm python go rust php].index_by(&:itself), validate: true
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
    return register_composer_package if php?
    return register_crate if rust?
    if go?
      return register_go_module
    end
    if npm? || python?
      pattern = python? ? PYTHON_MANIFEST : NPM_MANIFEST
      unless pattern.match?(manifest_path.to_s)
        errors.add(:manifest_path, :invalid)
        return false
      end
      manifest = repository.github_installation.with_rest_client do |api|
        package = read_manifest(api, manifest_path)
        next unless package.is_a?(Hash)
        next if python? ? python_workspace(package) : package.key?("workspaces")
        next if workspace_member?(api)
        python? ? package["project"] : package
      end
      name = manifest["name"] if manifest.is_a?(Hash)
      valid_name = name.is_a?(String) && (python? ? /\A#{PythonLockfile::NAME}\z/.match?(name) : NPM_NAME.match?(name) && name.size <= 214)
      unless valid_name
        errors.add(:manifest_path, python? ? :invalid_python_manifest : :invalid_npm_manifest)
        return false
      end
      self.name = python? ? PythonLockfile.normalize(name) : name
    end
    save
  rescue TomlRB::Error, JSON::ParserError, Octokit::NotFound
    errors.add(:manifest_path, python? ? :invalid_python_manifest : :invalid_npm_manifest)
    false
  end

  def runner_package
    fields = { ecosystem:, package: name, manifest: manifest_path }
    fields.merge!(gem: name, gemspec: manifest_path) if rubygems?
    fields
  end

  def lockfile_names
    case ecosystem
    when "php" then %w[composer.lock]
    when "rust" then %w[Cargo.lock]
    when "go" then %w[go.mod]
    when "python" then %w[uv.lock requirements.txt]
    when "npm" then %w[package-lock.json]
    else %w[Gemfile.lock]
    end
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

  def register_composer_package
    if COMPOSER_MANIFEST.match?(manifest_path.to_s)
      manifest = repository.github_installation.with_rest_client { |api| read_manifest(api, manifest_path) }
      if manifest.is_a?(Hash) && manifest.fetch("type", "library") == "library" && ComposerLockfile::NAME.match?(manifest["name"].to_s)
        self.name = manifest.fetch("name")
        return save
      end
    end
    errors.add(:manifest_path, :invalid_composer_manifest)
    false
  rescue JSON::ParserError, Octokit::NotFound
    errors.add(:manifest_path, :invalid_composer_manifest)
    false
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
    errors.add(:manifest_path, :invalid_cargo_manifest)
    false
  rescue TomlRB::Error, Octokit::NotFound
    errors.add(:manifest_path, :invalid_cargo_manifest)
    false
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
    errors.add(:manifest_path, :invalid_go_manifest)
    false
  rescue Octokit::NotFound, ArgumentError
    errors.add(:manifest_path, :invalid_go_manifest)
    false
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
#  ecosystem     :string           default("rubygems"), not null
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
