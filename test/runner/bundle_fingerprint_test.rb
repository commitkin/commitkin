require "test_helper"
require_relative "../../runner/assets/suite"

class BundleFingerprintTest < ActiveSupport::TestCase
  Spec = Struct.new(:full_name, :source, :full_gem_path, :extension_dir, :extensions)

  setup do
    @dir = Dir.mktmpdir
    @lock = File.join(@dir, "Gemfile.lock")
    File.write(@lock, "json (2.21.2)")
    @gem = File.join(@dir, "gems/json-2.21.2")
    @ext = File.join(@dir, "extensions/json-2.21.2")
    FileUtils.mkdir_p([ @gem, File.join(@ext, "nested") ])
    @spec = Spec.new("json-2.21.2", Bundler::Source::Rubygems.new, @gem, @ext, [ "ext/json/extconf.rb" ])
    FileUtils.touch(File.join(@ext, "gem.build_complete"))
    %w[gem_make.out mkmf.log].each { File.write(File.join(@ext, it), ".gem.1234") }
  end

  teardown do
    FileUtils.remove_entry(@dir)
  end

  test "only ignores log bytes at the root of a completed native build" do
    assert_no_changes -> { fingerprint } do
      File.write(File.join(@ext, "gem_make.out"), ".gem.5678")
      File.write(File.join(@ext, "mkmf.log"), "temporary.o")
    end
    log = File.join(@ext, "gem_make.out")
    assert_changes -> { fingerprint } do
      File.unlink(log)
      File.symlink("mkmf.log", log)
    end
    assert_changes -> { fingerprint } do
      File.unlink(log)
      File.symlink("other.log", log)
    end
    File.unlink(File.join(@ext, "gem.build_complete"))
    assert_changes -> { fingerprint } do
      File.write(File.join(@ext, "mkmf.log"), "ordinary file")
    end
    FileUtils.touch(File.join(@ext, "gem.build_complete"))
    @spec.extensions = []
    assert_changes -> { fingerprint } do
      File.write(File.join(@ext, "mkmf.log"), "changed")
    end
  end

  test "tracks source, native code, nested files, lockfile and package identity" do
    [ [ @gem, "gem_make.out" ], [ @gem, "mkmf.log" ], [ @gem, "json.rb" ], [ @ext, "nested/mkmf.log" ],
      [ @ext, "nested/gem_make.out" ], [ @ext, "parser.so" ], [ @ext, "README" ] ].each do |dir, name|
      File.write(File.join(dir, name), "old")
      assert_changes -> { fingerprint }, name do
        File.write(File.join(dir, name), "new")
      end
    end
    assert_changes -> { fingerprint } do
      File.write(@lock, "json (2.21.3)")
    end
    assert_changes -> { fingerprint } do
      @spec.full_name = "json-2.21.3"
    end
  end

  private

  def fingerprint
    BundleFingerprint.digest([ @spec ], @lock)
  end
end
