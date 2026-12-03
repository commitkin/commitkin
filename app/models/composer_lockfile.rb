class ComposerLockfile
  NAME = %r{\A[a-z0-9]([_.-]?[a-z0-9]+)*/[a-z0-9](([_.]|-{1,2})?[a-z0-9]+)*\z}

  REFERENCE = /\A(?:[0-9a-f]{40}|[0-9a-f]{64})\z/i

  def self.parse(contents, manifest_contents)
    lock = JSON.parse(contents)
    manifest = JSON.parse(manifest_contents)
    return unless lock.is_a?(Hash) && manifest.is_a?(Hash)
    groups = [ lock["packages"], lock.fetch("packages-dev", []) ]
    return unless groups.all? { |group| group.is_a?(Array) && group.all? { |entry| entry.is_a?(Hash) && entry["name"].is_a?(String) && entry["version"].is_a?(String) } }
    packages = groups.flatten(1)
    return unless [ manifest, *packages ].all? do |entry|
      %w[require require-dev replace provide].all? { |key| !entry.key?(key) || entry[key].is_a?(Hash) }
    end
    new(manifest, packages)
  rescue JSON::ParserError
    nil
  end

  def initialize(manifest, packages)
    @manifest, @packages = manifest, packages
  end

  def match(name)
    entries = @packages.select { |package| package["name"] == name }
    substitute = ([ @manifest ] + @packages).find do |package|
      %w[replace provide].any? { |key| package[key]&.key?(name) }
    end
    entry = entries.first
    return unless entry || substitute

    direct = %w[require require-dev].any? { |key| @manifest[key]&.key?(name) }
    issue = if substitute || entries.size != 1
      "php_substitute"
    elsif entry.fetch("type", "library") != "library"
      "php_installer"
    elsif !versioned_zip?(entry)
      "php_source"
    end
    version = entry ? entry["version"] : (substitute.fetch("replace", {})[name] || substitute.fetch("provide", {})[name])
    { locked_version: version.to_s, direct:, discovery_issue: issue }
  end

  private

  def versioned_zip?(entry)
    dist = entry["dist"]
    return false unless dist.is_a?(Hash) && dist["type"] == "zip" && dist["url"].to_s.start_with?("https://")
    source = entry["source"]
    dist["shasum"].to_s.match?(/\A[0-9a-f]{40}\z/i) || REFERENCE.match?(dist["reference"].to_s) ||
      (source.is_a?(Hash) && REFERENCE.match?(source["reference"].to_s))
  end
end
