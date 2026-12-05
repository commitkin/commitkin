class GemLockfile < Lockfile
  def self.parse(contents)
    new(Bundler::LockfileParser.new(contents))
  end

  def initialize(lock)
    @lock = lock
  end

  def match(name)
    spec = @lock.specs.find { it.name == name }
    { locked_version: spec.version.to_s, direct: @lock.dependencies.key?(name) } if spec
  end
end
