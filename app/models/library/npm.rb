class Library::Npm < Library
  LOCKFILES = { "package-lock.json" => NpmLockfile }.freeze
  NAME = %r{\A(?:@[a-z0-9][a-z0-9._-]*/)?[a-z0-9][a-z0-9._-]*\z}
  MANIFEST = manifest_pattern("package.json")

  validates :name, length: { maximum: 214 }, format: { with: NAME }
  validates :manifest_path, format: { with: MANIFEST }

  def register
    return reject_manifest(:invalid) unless MANIFEST.match?(manifest_path.to_s)
    package = registrable_manifest { |manifest| manifest unless manifest.key?("workspaces") }
    name = package["name"] if package
    return reject_manifest(:invalid_npm_manifest) unless NAME.match?(name) && name.size <= 214
    self.name = name
    super
  rescue *MALFORMED_MANIFEST => exception
    reject_malformed_manifest(:invalid_npm_manifest, exception)
  end

  def frameworks
    %w[node jest vitest]
  end

  def test_command?(args, framework)
    args.first(2) == %w[npm test] || (args.first(2) == %w[npm run] && args[2].to_s.match?(/\A[\w:-]+\z/)) ||
      (framework == "node" && args.first(2) == %w[node --test])
  end

  private

  def workspace_includes?(parent, relative)
    globs = parent["workspaces"]
    # npm lists workspaces as an array; Yarn also accepts { packages: [...] }.
    globs = globs["packages"] if globs.is_a?(Hash)
    Array(globs).any? { File.fnmatch?(it.delete_suffix("/"), relative, WORKSPACE_GLOB) }
  end
end
