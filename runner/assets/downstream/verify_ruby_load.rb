require "json"
require "digest"
require "rbconfig"

module CommitkinRubyLoadProof
  @compiled = {}
  @roots = nil
  @proof_file = ENV["COMMITKIN_LOAD_PROOF"] || "/tmp/commitkin-ruby-loads.jsonl"

  def self.roots
    return @roots unless @roots.nil?

    raw = ENV["COMMITKIN_TARGET_ROOTS"]
    if raw.nil? || raw.empty?
      @roots = []
      return @roots
    end
    parsed = JSON.parse(raw)
    @roots = parsed.filter_map do |entry|
      root = entry["root"].to_s
      next if root.empty? || !File.exist?(root)

      {
        name: entry["name"].to_s,
        root: File.realpath(root) + File::SEPARATOR,
        ext_root: (entry["ext_root"] && File.exist?(entry["ext_root"])) ? File.realpath(entry["ext_root"]) + File::SEPARATOR : nil,
      }
    end
  rescue StandardError
    @roots = []
  end

  # Preserve the bytes seen by Ruby even if later hooks restore a file.
  def self.compiled(path)
    return unless path && roots.any? { |entry| path.start_with?(entry[:root]) }

    @compiled[path] = Digest::SHA256.file(path).hexdigest
  end

  def self.collect
    return [] if roots.empty?

    dlext = ".#{RbConfig::CONFIG["DLEXT"] || "so"}"
    records = []
    seen = {}
    $LOADED_FEATURES.each do |feat|
      next unless feat.is_a?(String) && File.exist?(feat)

      real = begin
        File.realpath(feat)
      rescue StandardError
        next
      end
      next if seen[real]

      roots.each do |entry|
        in_gem = real.start_with?(entry[:root])
        in_ext = entry[:ext_root] && real.start_with?(entry[:ext_root])
        next unless in_gem || in_ext

        seen[real] = true
        is_binary = real.end_with?(dlext) || real.end_with?(".so") || real.end_with?(".bundle")
        rec = {
          package: entry[:name],
          file: real,
          binary: is_binary,
        }
        rec[:sha256] = @compiled.fetch(real) { Digest::SHA256.file(real).hexdigest }
        records << rec
        break
      end
    end
    records
  end

  def self.event(record)
    File.open(@proof_file, "a") { |file| file.puts(JSON.generate(record)) }
  end

  module MinitestResults
    def record(result)
      CommitkinRubyLoadProof.event(test: "#{result.class_name}##{result.name}", skipped: result.skipped?)
      super
    end
  end

  module RSpecResults
    def example_finished(example)
      CommitkinRubyLoadProof.event(test: [example.id, example.full_description],
        skipped: example.execution_result.status == :pending, dry_run: RSpec.configuration.dry_run?)
      super
    end
  end

  def self.observe(reporter)
    case reporter.name
    when "Minitest::CompositeReporter"
      reporter.prepend(MinitestResults)
    when "RSpec::Core::Reporter"
      reporter.prepend(RSpecResults)
    end
  end

  def self.flush!
    records = collect
    return if records.empty?

    File.open(@proof_file, "a") do |f|
      f.flock(File::LOCK_EX)
      records.each { |rec| f.puts(JSON.generate(rec)) }
      f.flock(File::LOCK_UN)
    end
  rescue StandardError
    nil
  end
end

# The preload runs before Bundler loads the consumer's chosen test framework.
TracePoint.new(:script_compiled) do |trace|
  CommitkinRubyLoadProof.compiled(trace.instruction_sequence.absolute_path)
end.enable

CommitkinRubyLoadProof.observe(Minitest::CompositeReporter) if defined?(Minitest::CompositeReporter)
CommitkinRubyLoadProof.observe(RSpec::Core::Reporter) if defined?(RSpec::Core::Reporter)
TracePoint.new(:end) { |trace| CommitkinRubyLoadProof.observe(trace.self) if trace.self.is_a?(Module) }.enable

at_exit do
  if defined?(RSpec::Core) && RSpec.respond_to?(:configuration) && RSpec.configuration.dry_run?
    CommitkinRubyLoadProof.event(dry_run: true)
  end
  CommitkinRubyLoadProof.flush!
end
