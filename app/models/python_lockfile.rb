class PythonLockfile
  NAME = /[a-zA-Z0-9](?:[a-zA-Z0-9._-]*[a-zA-Z0-9])?/

  def self.normalize(name)
    name.downcase.gsub(/[-_.]+/, "-")
  end

  def self.uv(contents)
    lock = TomlRB.parse(contents)
    packages = lock["package"]
    return unless lock["version"] == 1 && packages.is_a?(Array) && packages.all?(Hash)
    root = packages.find { |p| [ { "editable" => "." }, { "virtual" => "." } ].include?(p["source"]) }
    workspace = lock["manifest"].is_a?(Hash) && lock["manifest"].key?("members")
    direct = if root
      groups = %w[optional-dependencies dev-dependencies].filter_map { |key| root[key] if root[key].is_a?(Hash) }
      deps = Array(root["dependencies"]) + groups.flat_map { |group| group.values.flatten }
      deps.each_with_object(Hash.new(false)) do |dep, relationships|
        relationships[normalize(dep["name"])] = true if dep.is_a?(Hash) && dep["name"].is_a?(String)
      end
    end
    entries = packages.filter_map do |pkg|
      next if pkg == root || !pkg["name"].is_a?(String)
      issue = "python_source" unless pkg["source"].is_a?(Hash) && pkg["source"]["registry"]
      [ normalize(pkg["name"]), pkg["version"], issue ]
    end
    # The runner installs the whole exported lock with pinned hashes, so any local or VCS package blocks every target.
    issue = if workspace then "python_workspace" elsif entries.any?(&:third) then "python_source" end
    new(entries, direct, issue)
  rescue TomlRB::Error
    nil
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
    metadata = project["project"]
    deps = metadata.is_a?(Hash) ? Array(metadata["dependencies"]) : []
    groups = project["dependency-groups"]
    deps += groups.values.flatten if groups.is_a?(Hash)
    extras = metadata["optional-dependencies"] if metadata.is_a?(Hash)
    deps += extras.values.flatten if extras.is_a?(Hash)
    # A declared dependency list makes an unlisted requirement transitive rather than unknown.
    declared = metadata.is_a?(Hash) && metadata.key?("dependencies")
    direct = deps.grep(String).each_with_object(declared ? Hash.new(false) : {}) do |requirement, relationships|
      name = requirement.strip[/\A(#{NAME})(?=\s|\[|[<>=!~;@]|\z)/, 1]
      relationships[normalize(name)] = true if name
    end
    uv = project["tool"]["uv"] if project["tool"].is_a?(Hash)
    [ direct, ("python_workspace" if uv.is_a?(Hash) && uv.key?("workspace")) ]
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
