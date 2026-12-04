class Library::Rubygems < Library
  LOCKFILES = %w[Gemfile.lock].freeze

  validates :name, format: { with: /\A[a-zA-Z0-9][a-zA-Z0-9_.-]*\z/ }
  validates :manifest_path, format: { with: %r{\A(?:[\w-]+/)*[\w.-]+\.gemspec\z} }

  # A gemspec is Ruby code, so the maintainer enters the gem's name.
  def reads_name_from_manifest?
    false
  end

  def match_lockfile(lock, **)
    spec = lock.specs.find { it.name == name }
    { locked_version: spec.version.to_s, direct: lock.dependencies.key?(name) } if spec
  end
end
