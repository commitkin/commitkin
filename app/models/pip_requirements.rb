class PipRequirements < PythonLockfile
  def self.companions(path, files)
    manifest = directory(path) + "pyproject.toml"
    files.include?(manifest) ? { manifest => files.sha(manifest) } : {}
  end

  # An app that commits a discoverable uv.lock beside its requirements.txt is read from the lock.
  def self.superseded?(path, files)
    lock = directory(path) + "uv.lock"
    files.include?(lock) && UvLockfile.discoverable?(lock, files)
  end

  def self.read(path, contents, files)
    parse(contents, manifest: files.read(directory(path) + "pyproject.toml"))
  end

  def self.parse(contents, manifest: nil)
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
end
