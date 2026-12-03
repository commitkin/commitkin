class NpmLockfile
  def self.parse(contents)
    data = JSON.parse(contents)
    new(data["packages"]) if data.is_a?(Hash) && [ 2, 3 ].include?(data["lockfileVersion"]) && data["packages"].is_a?(Hash)
  rescue JSON::ParserError
    nil
  end

  def initialize(packages)
    @packages = packages
  end

  def match(name)
    root = @packages[""]
    return unless root.is_a?(Hash)
    matches = @packages.select do |path, entry|
      entry.is_a?(Hash) && (path.end_with?("/node_modules/#{name}") || path == "node_modules/#{name}" ||
        (path.include?("node_modules/") && entry["name"] == name))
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
    direct = %w[dependencies devDependencies optionalDependencies peerDependencies].any? { |key| root[key].is_a?(Hash) && root[key].key?(name) }
    { locked_version: entry["version"].to_s, direct:, discovery_issue: issue }
  end
end
