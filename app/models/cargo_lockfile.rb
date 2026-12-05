require "pathname"

class CargoLockfile < Lockfile
  MANIFEST = "Cargo.toml"
  REGISTRY = "registry+https://github.com/rust-lang/crates.io-index"
  REGISTRY_ALIASES = [ "crates-io", REGISTRY.delete_prefix("registry+"), "sparse+https://index.crates.io/" ].freeze
  NAME = /\A[A-Za-z0-9_-]{1,64}\z/
  DEPENDENCY_TABLES = %w[dependencies build-dependencies dev-dependencies]

  # Its own manifest, and any ancestor that may declare a workspace around it.
  def self.companions(path, files)
    [ directory(path) + MANIFEST, *ancestor_paths(path).map(&:first) ].filter_map { [ it, files.sha(it) ] if files.include?(it) }.to_h
  end

  def self.read(path, contents, files)
    ancestors = ancestor_paths(path).filter_map do |file, relative|
      parent = files.read(file)
      [ TomlRB.parse(parent), relative ] if parent
    end
    parse(contents, TomlRB.parse(files.read(directory(path) + MANIFEST)), ancestors:)
  end

  def self.parse(lock, cargo, ancestors:)
    new(TomlRB.parse(lock)["package"], cargo, ancestors:)
  end

  def self.ancestor_paths(path)
    directory = Pathname.new(path).dirname
    return [] if directory.to_s == "."
    (directory.ascend.drop(1) + [ Pathname.new(".") ]).uniq.map do |parent|
      [ parent.join("Cargo.toml").cleanpath.to_s, directory.relative_path_from(parent).to_s ]
    end
  end

  # A manifest without [package] is a virtual workspace root.
  def self.workspace?(manifest, ancestors)
    return true if !manifest.key?("package") || manifest["package"].key?("workspace")
    return manifest["workspace"].fetch("members", []).any? { it != "." } if manifest.key?("workspace")
    ancestors.any? do |parent, relative|
      parent.key?("workspace") && parent["workspace"].fetch("exclude", []).none? { excluded?(it, relative) }
    end
  end

  # Cargo excludes a path and everything below it; the entries aren't globs.
  def self.excluded?(exclude, relative)
    excluded = Pathname.new(exclude).cleanpath
    Pathname.new(relative).ascend.include?(excluded)
  end
  private_class_method :excluded?

  def initialize(packages, manifest, ancestors:)
    @packages = packages.group_by { it["name"] }
    @workspace = CargoLockfile.workspace?(manifest, ancestors)
    sections = [ manifest, *manifest.fetch("target", {}).values ]
    @dependencies = sections.flat_map do |section|
      DEPENDENCY_TABLES.flat_map { |key| section.fetch(key, {}).map { |alias_name, spec| published_name(alias_name, spec) } }
    end
    @overrides = manifest.fetch("patch", {}).slice(*REGISTRY_ALIASES).values.flat_map do |patch|
      patch.map { |key, spec| published_name(key, spec) }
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

  private

  # A dependency is either a version string or a table that may rename the package.
  def published_name(key, spec)
    spec.is_a?(Hash) ? spec.fetch("package", key) : key
  end
end
