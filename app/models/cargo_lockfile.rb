require "pathname"

class CargoLockfile
  REGISTRY = "registry+https://github.com/rust-lang/crates.io-index"
  REGISTRY_ALIASES = [ "crates-io", REGISTRY.delete_prefix("registry+"), "sparse+https://index.crates.io/" ].freeze
  NAME = /\A[A-Za-z0-9_-]{1,64}\z/
  DEPENDENCY_TABLES = %w[dependencies build-dependencies dev-dependencies]

  def self.parse(lock, cargo, ancestors:)
    packages = TomlRB.parse(lock)["package"]
    return unless packages.is_a?(Array) && packages.all? { |p| p.is_a?(Hash) && p["name"].is_a?(String) && p["version"].is_a?(String) }
    target_tables = cargo.fetch("target", {})
    patches = cargo.fetch("patch", {})
    return unless target_tables.is_a?(Hash) && patches.is_a?(Hash) && patches.values.all?(Hash) && cargo.fetch("replace", {}).is_a?(Hash)
    sections = [ cargo, *target_tables.values ]
    return unless sections.all? { |section| section.is_a?(Hash) && DEPENDENCY_TABLES.all? { |k| section.fetch(k, {}).is_a?(Hash) } }
    new(packages, cargo, ancestors:)
  rescue TomlRB::Error
    nil
  end

  def self.ancestor_paths(path)
    directory = Pathname.new(path).dirname
    return [] if directory.to_s == "."
    (directory.ascend.drop(1) + [ Pathname.new(".") ]).uniq.map do |parent|
      [ parent.join("Cargo.toml").cleanpath.to_s, directory.relative_path_from(parent).to_s ]
    end
  end

  def self.workspace?(manifest, ancestors)
    return true unless manifest["package"].is_a?(Hash)
    return true if manifest["package"].key?("workspace")
    if (workspace = manifest["workspace"])
      return true unless workspace.is_a?(Hash)
      return Array(workspace["members"]).any? { |member| member != "." }
    end
    ancestors.any? do |parent, relative|
      workspace = parent["workspace"]
      next false unless workspace
      next true unless workspace.is_a?(Hash)
      Array(workspace["exclude"]).none? { |glob| glob.is_a?(String) && File.fnmatch?(glob, relative, File::FNM_PATHNAME | File::FNM_EXTGLOB) }
    end
  end

  def initialize(packages, manifest, ancestors:)
    @packages = packages.group_by { it.fetch("name") }
    @workspace = CargoLockfile.workspace?(manifest, ancestors)
    sections = [ manifest, *manifest.fetch("target", {}).values ]
    @dependencies = sections.flat_map do |section|
      DEPENDENCY_TABLES.flat_map { |key| section.fetch(key, {}).map { |alias_name, spec| spec.is_a?(Hash) ? spec.fetch("package", alias_name) : alias_name } }
    end
    @overrides = manifest.fetch("patch", {}).slice(*REGISTRY_ALIASES).values.flat_map do |patch|
      patch.map { |key, spec| spec.is_a?(Hash) ? spec.fetch("package", key) : key }
    end + manifest.fetch("replace", {}).keys.map { it.split(":").first }
  end

  def match(name)
    rows = @packages[name]
    return unless rows
    issue = if @workspace
      "rust_workspace"
    elsif rows.many?
      "rust_multiple"
    elsif @overrides.include?(name)
      "rust_override"
    elsif rows.first["source"] != REGISTRY || !rows.first["checksum"].to_s.match?(/\A[0-9a-f]{64}\z/)
      "rust_source"
    end
    { locked_version: rows.pluck("version").uniq.join(", "), direct: @dependencies.include?(name), discovery_issue: issue }
  end
end
