class UvLockfile < PythonLockfile
  MANIFEST = "pyproject.toml"

  def self.parse(contents)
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
end
