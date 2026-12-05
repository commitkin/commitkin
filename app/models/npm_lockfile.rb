class NpmLockfile < Lockfile
  MANIFEST = "package.json"

  def self.parse(contents)
    data = JSON.parse(contents)
    new(data["packages"]) if [ 2, 3 ].include?(data["lockfileVersion"])
  end

  def initialize(packages)
    @packages = packages
  end

  def match(name)
    root = @packages[""]
    matches = @packages.select do |path, entry|
      path.end_with?("/node_modules/#{name}") || path == "node_modules/#{name}" || (path.include?("node_modules/") && entry["name"] == name)
    end
    return if matches.empty?
    entry = matches.values.first
    issue = if root.key?("workspaces") || entry["link"]
      "npm_workspace"
    elsif matches.size > 1
      "npm_multiple_copies"
    elsif matches.keys.first.split("node_modules/").last != name || entry.fetch("name", name) != name
      "npm_alias"
    elsif entry["inBundle"] || !entry["resolved"].to_s.start_with?("https://") || entry["integrity"].blank?
      "npm_source"
    end
    direct = %w[dependencies devDependencies optionalDependencies peerDependencies].any? { root.dig(it, name) }
    { locked_version: entry["version"].to_s, direct:, discovery_issue: issue }
  end
end
