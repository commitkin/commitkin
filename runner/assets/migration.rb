require "bundler"
require_relative "suite"

mode = ARGV.shift
if mode == "install"
  specs = Bundler.load.specs
  gem = specs.find { |spec| spec.name == ARGV.fetch(0) } or abort "Target gem missing from bundle"
  entry = File.realpath(gem.full_gem_path)
  File.write("/opt/commitkin/target", entry)
  puts JSON.generate(ruby: RUBY_VERSION, bundler: Bundler::VERSION, entry: entry,
    version: gem.version.to_s, integrity: Digest::SHA256.file(gem.cache_file).hexdigest,
    files: BundleFingerprint.digest(specs, "Gemfile.lock"))
  exit
end

def verify_loaded_gem
  root = File.read("/opt/commitkin/target") + "/"
  abort "Target gem was not loaded" unless $LOADED_FEATURES.any? { |file| file.start_with?(root) && File.realpath(file).start_with?(root) }
end

if mode == "probe"
  load File.expand_path("commitkin_probe.rb")
  verify_loaded_gem
  File.rename("/tmp/observations.json", "/tmp/verified.json")
  exit
end

require "minitest/autorun"

class MigrationReporter < Minitest::AbstractReporter
  TESTS = ARGV.shift(ARGV.length).map { |file| File.expand_path(file) }

  def self.minitest_plugin_init(options)
    Minitest.reporter << new
  end

  def initialize
    super
    @missing = TESTS.dup
    @passed = []
    @failures = []
    @skipped = @assertions = 0
  end

  def record(result)
    file = File.expand_path(result.source_location.first)
    abort "Unexpected test source #{file}" unless TESTS.include?(file)
    @missing.delete(file)
    id = "#{result.class_name}##{result.name}"
    @assertions += result.assertions
    if result.skipped?
      @skipped += 1
    elsif result.passed?
      @passed << id
    else
      @failures << "#{id}: #{result.failure.message}"
    end
  end

  def report
    abort "No Minitest results from #{@missing.join(", ")}" if @missing.any?
    verify_loaded_gem
    status = @failures.empty? ? 0 : 1
    File.write("/tmp/tests-#{status}.json", JSON.generate(passed: @passed, failures: @failures, skipped: @skipped, assertions: @assertions))
  end
end

MigrationReporter::TESTS.each { |file| require file }
if Minitest.respond_to?(:register_plugin)
  Minitest.register_plugin(MigrationReporter)
else
  # Older Minitest skips plugin discovery once any extension is registered.
  Minitest.load_plugins unless ENV["MT_NO_PLUGINS"]
  module Minitest
    def self.plugin_commitkin_init(options)
      reporter << MigrationReporter.new
    end
  end
  Minitest.extensions << "commitkin"
end
