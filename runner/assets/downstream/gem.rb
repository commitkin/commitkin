require "json"
require "bundler"
require "/suite.rb" unless ENV["COMMITKIN_RSPEC"] == "1"

module CommitkinTargetTracker
  def self.install!(framework: false)
    @root = File.realpath(ENV.fetch("COMMITKIN_TARGET")) + "/"
    @framework = framework
    @preloaded = target_files
    @requested = {}
    return if !framework && @preloaded.empty?

    consumer_root = File.realpath("/tmp/consumer") + "/"
    requested = @requested
    Kernel.prepend(Module.new do
      define_method(:require) do |path|
        result = super(path)
        loc = caller_locations(1, 1).first&.absolute_path
        if loc && File.exist?(loc) && File.realpath(loc).start_with?(consumer_root)
          _, file = $LOAD_PATH.resolve_feature_path(path)
          requested[File.realpath(file)] = true if file
        end
        result
      end
    end)
  end

  def self.target_files
    $LOADED_FEATURES.select do |file|
      file.start_with?(@root) && File.exist?(file) && File.realpath(file).start_with?(@root)
    end
  end

  def self.loaded_in_process
    target_files.select { |file| @requested[file] || (!@framework && !@preloaded.include?(file)) }
  end
end

if ENV["COMMITKIN_RSPEC"] == "1"
  require "rspec/core"
  # RSpec loads some of its own components lazily, even for an empty example.
  framework = %w[rspec-core rspec-support rspec-expectations rspec-mocks].any? do |gem|
    Gem.loaded_specs[gem]&.full_gem_path == ENV.fetch("COMMITKIN_TARGET")
  end
  CommitkinTargetTracker.install!(framework: framework)

  class CommitkinRSpecFormatter
    RSpec::Core::Formatters.register self, :example_passed, :example_failed, :example_pending, :dump_summary

    def initialize(_output)
      @results = { passed: [], failed: [], skipped: [], failures: [] }
    end

    def example_passed(notification)
      @results[:passed] << notification.example.id
    end

    def example_pending(notification)
      @results[:skipped] << notification.example.id
    end

    def example_failed(notification)
      ex = notification.example
      @results[:failed] << ex.id
      @results[:failures] << "#{ex.id}: #{ex.exception&.message}"
    end

    def dump_summary(_summary)
      if RSpec.configuration.dry_run?
        File.write("/tmp/results.json", JSON.generate(dry_run: true))
        return
      end
      @results[:loaded] = CommitkinTargetTracker.loaded_in_process.uniq.sort.take(3)
      File.write("/tmp/results.json", JSON.generate(@results))
    end
  end
  return
end

mode, name = ARGV.shift(2)
if mode == "inspect"
  specs = Bundler.load.specs
  target, *others = specs.select { |spec| spec.name == name }
  abort "Expected one installed gem" unless target && others.empty?
  registry = target.source.is_a?(Bundler::Source::Rubygems)
  puts JSON.generate(version: target.version.to_s, root: File.realpath(target.full_gem_path),
    registry: registry, cache: target.cache_file,
    dependencies: BundleFingerprint.digest(specs.reject { |spec| spec.name == name }, "Gemfile.lock"))
  exit
end

if mode == "install"
  require "rubygems/package"
  require "fileutils"
  gem = Gem::Package.new("/inputs/change.tar")
  abort "Expected matching pure Ruby gem" unless gem.spec.name == name && gem.spec.extensions.empty?
  root = "/tmp/target"
  gem.extract_files(root)
  File.write("#{root}/#{name}.gemspec", gem.spec.to_ruby)
  FileUtils.cp("Gemfile.lock", "/tmp/Override.lock")
  File.write("/tmp/Override", <<~GEMFILE)
    eval_gemfile #{File.expand_path("Gemfile").dump}
    declared = dependencies.select { |dep| dep.name == #{name.dump} }
    raise "Gem version outside requirement" unless declared.all? { |dep| dep.requirement.satisfied_by?(Gem::Version.new(#{gem.spec.version.to_s.dump})) }
    if declared.empty?
      gem #{name.dump}, path: #{root.dump}, require: false
    else
      # Bundler includes the version in the lockfile source for an exact pin.
      requirement = declared.first.requirement
      options = requirement.exact? ? { name: #{name.dump}, version: requirement.requirements.first.last.to_s } : {}
      replacement = path(#{root.dump}, options) {}
      declared.each { |dep| dep.source = replacement }
    end
  GEMFILE
  exit
end

require "minitest/autorun"
class DownstreamReporter < Minitest::AbstractReporter
  def self.minitest_plugin_init(options)
    Minitest.reporter << new
  end

  def initialize
    super
    @results = { passed: [], failed: [], skipped: [], failures: [] }
  end

  def record(result)
    id = "#{result.class_name}##{result.name}"
    if result.skipped?
      @results[:skipped] << id
    elsif result.passed?
      @results[:passed] << id
    else
      @results[:failed] << id
      @results[:failures] << "#{id}: #{result.failure.message}"
    end
  end

  def report
    loaded = CommitkinTargetTracker.loaded_in_process
    Dir.glob("/tmp/commitkin-loaded-*.json").each do |path|
      loaded.concat(JSON.parse(File.read(path)))
      File.delete(path)
    end
    @results[:loaded] = loaded.uniq.sort.take(3)
    File.write("/tmp/results.json", JSON.generate(@results))
  end
end

if Minitest.respond_to?(:register_plugin)
  Minitest.register_plugin(DownstreamReporter)
else
  Minitest.load_plugins
  module Minitest
    def self.plugin_commitkin_init(options)
      reporter << DownstreamReporter.new
    end
  end
  Minitest.extensions << "commitkin"
end

CommitkinTargetTracker.install!
ARGV.shift(ARGV.length).each { |file| require file }

if defined?(ActiveSupport::Testing::Parallelization) &&
    ActiveSupport::Testing::Parallelization.respond_to?(:run_cleanup_hook)
  ActiveSupport::Testing::Parallelization.run_cleanup_hook do
    loaded = CommitkinTargetTracker.loaded_in_process
    File.write("/tmp/commitkin-loaded-#{Process.pid}.json", JSON.generate(loaded)) unless loaded.empty?
  end
end
