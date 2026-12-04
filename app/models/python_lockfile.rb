class PythonLockfile
  NAME = /[a-zA-Z0-9](?:[a-zA-Z0-9._-]*[a-zA-Z0-9])?/

  def self.normalize(name)
    name.downcase.gsub(/[-_.]+/, "-")
  end

  def self.uv(contents)
    lock = TomlRB.parse(contents)
    return unless lock["version"] == 1
    packages = lock["package"]
    root = packages.find { |p| [ { "editable" => "." }, { "virtual" => "." } ].include?(p["source"]) }
    if root
      direct = Hash.new(false)
      groups = %w[optional-dependencies dev-dependencies].flat_map { |key| root.fetch(key, {}).values.flatten }
      [ *root["dependencies"], *groups ].each { direct[normalize(it["name"])] = true }
    end
    entries = (packages - [ root ]).map do |pkg|
      [ normalize(pkg["name"]), pkg["version"], ("python_source" unless pkg.dig("source", "registry")) ]
    end
    # The runner installs the whole exported lock with pinned hashes, so any local or VCS package blocks every target.
    issue = if lock.dig("manifest", "members") then "python_workspace" elsif entries.any?(&:third) then "python_source" end
    new(entries, direct, issue)
  end

  def self.pip(contents, manifest: nil)
    direct, issue = pip_metadata(manifest)
    entries = contents.gsub(/\\\r?\n/, " ").lines.filter_map do |line|
      line = line.sub(/(?:\A|\s)#.*$/, "").strip
      next if line.empty?
      requirement, *hashes = line.split(/\s+--hash=/)
      pin = requirement.match(/\A(#{NAME})(?:\[[\w., -]+\])?\s*==\s*([\w.+!-]+)(?:\s*;[^@\\]+)?\z/)
      issue ||= "python_pins" unless pin && hashes.any? && hashes.all? { |hash| hash.match?(/\Asha256:[0-9a-f]{64}\z/i) }
      name = pin&.[](1) || line[/[#&]egg=(#{NAME})/, 1] || line[/\A(#{NAME})/, 1]
      [ normalize(name), pin&.[](2), nil ] if name
    end
    new(entries, direct, issue)
  end

  def self.pip_metadata(manifest)
    return [ {}, nil ] unless manifest
    project = TomlRB.parse(manifest)
    metadata = project.fetch("project", {})
    deps = [ *metadata["dependencies"], *project.fetch("dependency-groups", {}).values.flatten, *metadata.fetch("optional-dependencies", {}).values.flatten ]
    # A declared dependency list makes an unlisted requirement transitive rather than unknown.
    direct = metadata.key?("dependencies") ? Hash.new(false) : {}
    # Dependency groups can also hold { include-group = "…" } tables, which name no package.
    deps.grep(String).each do |requirement|
      name = requirement.strip[/\A(#{NAME})(?=\s|\[|[<>=!~;@]|\z)/, 1]
      direct[normalize(name)] = true if name
    end
    [ direct, ("python_workspace" if project.dig("tool", "uv", "workspace")) ]
  rescue TomlRB::Error
    [ {}, nil ]
  end
  private_class_method :pip_metadata

  def initialize(entries, direct, issue)
    @packages = entries.group_by(&:first)
    @direct = direct || {}
    @issue = issue
  end

  def match(name)
    name = self.class.normalize(name)
    rows = @packages[name]
    return unless rows
    { locked_version: rows.filter_map(&:second).uniq.join(", "), direct: @direct[name], discovery_issue: @issue || rows.filter_map(&:third).first }
  end
end
