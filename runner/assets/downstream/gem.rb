require "json"
require "bundler"
require "/suite.rb"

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
    dependencies.reject! { |dep| dep.name == #{name.dump} }
    gem #{name.dump}, path: #{root.dump}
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
    root = ENV.fetch("COMMITKIN_TARGET") + "/"
    @results[:loaded] = $LOADED_FEATURES.select { |file| file.start_with?(root) && File.realpath(file).start_with?(root) }.sort.take(3)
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
ARGV.shift(ARGV.length).each { |file| require file }
