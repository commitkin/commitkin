class ComposerLockfile < Lockfile
  MANIFEST = "composer.json"
  NAME = %r{\A[a-z0-9]([_.-]?[a-z0-9]+)*/[a-z0-9](([_.]|-{1,2})?[a-z0-9]+)*\z}

  REFERENCE = /\A(?:[0-9a-f]{40}|[0-9a-f]{64})\z/i

  def self.companions(path, files)
    manifest = directory(path) + MANIFEST
    { manifest => files.sha(manifest) }
  end

  def self.read(path, contents, files)
    parse(contents, files.read(directory(path) + MANIFEST))
  end

  def self.parse(contents, manifest_contents)
    lock = JSON.parse(contents)
    new(JSON.parse(manifest_contents), [ *lock["packages"], *lock["packages-dev"] ])
  end

  def initialize(manifest, packages)
    @manifest, @packages = manifest, packages
  end

  def match(name)
    entries = @packages.select { |package| package["name"] == name }
    substitute = ([ @manifest ] + @packages).find do |package|
      %w[replace provide].any? { |key| package.fetch(key, {}).key?(name) }
    end
    entry = entries.first
    return unless entry || substitute

    direct = %w[require require-dev].any? { |key| @manifest.fetch(key, {}).key?(name) }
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
    return false unless entry.dig("dist", "type") == "zip" && entry.dig("dist", "url").to_s.start_with?("https://")
    entry.dig("dist", "shasum").to_s.match?(/\A[0-9a-f]{40}\z/i) || REFERENCE.match?(entry.dig("dist", "reference").to_s) ||
      REFERENCE.match?(entry.dig("source", "reference").to_s)
  end
end
