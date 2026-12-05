require "fileutils"
require "json"
require "digest"
require "rubygems/package"
require "open3"
require "tmpdir"

def run!(*args)
  system(*args, exception: true)
end

FileUtils.mkdir_p("/work")
Dir.chdir("/work")
run!("tar", "xf", "/inputs/source.tar", "--strip-components=1")
mode, path, name = ARGV
if mode == "build"
  run!("git", "init", "-q")
  run!("git", "add", "-f", ".")
  Dir.chdir(File.dirname(path))
  run!("sh", "-ec", ENV.fetch("COMMITKIN_BUILD_SETUP")) unless ENV.fetch("COMMITKIN_BUILD_SETUP", "").empty?
  run!("gem", "build", File.basename(path), "--output", "/output/change.gem")
  exit
end

Dir.chdir(File.dirname(path))
if mode == "prepare"
  run!("bundle", "install")
  exit
end

archive = "/inputs/change.gem"
package = Gem::Package.new(archive)
abort "Unexpected gem name" unless package.spec.name == name
artifact = Digest::SHA256.file(archive).hexdigest
# Bundler preparation may already have installed the published gem at the exact same version.
install_dir = Dir.mktmpdir("commitkin-gem-")
run!("gem", "install", "--install-dir", install_dir, "--local", "--no-document", "--ignore-dependencies", archive)
source = File.join(install_dir, "gems", package.spec.full_name)
File.write(File.join(source, "#{name}.gemspec"), package.spec.to_ruby)
ENV["BUNDLE_GEMFILE"] = File.expand_path(".commitkin.Gemfile")
ENV.delete("BUNDLE_FROZEN")
ENV["BUNDLE_DEPLOYMENT"] = "false"
FileUtils.cp("Gemfile.lock", ENV.fetch("BUNDLE_GEMFILE") + ".lock")
File.write(ENV.fetch("BUNDLE_GEMFILE"), <<~GEMFILE)
  eval_gemfile "Gemfile"
  declared = dependencies.select { |dep| dep.name == #{name.dump} }
  raise "Gem version outside the consumer requirement" unless declared.all? { |dep| dep.requirement.satisfied_by?(Gem::Version.new(#{package.spec.version.to_s.dump})) }
  dependencies.reject! { |dep| dep.name == #{name.dump} }
  gem #{name.dump}, path: #{source.dump}
GEMFILE
run!("bundle", "install", "--local")
# Setup can change the bundle, so the bundle is verified after it. The installed gem must stay as installed.
installed_tree = lambda do
  Dir.glob("**/*", File::FNM_DOTMATCH, base: install_dir).sort.map do |entry|
    file = File.join(install_dir, entry)
    [ entry, File.ftype(file), File.symlink?(file) ? File.readlink(file) : (Digest::SHA256.file(file).hexdigest if File.file?(file)) ]
  end
end
before_setup = installed_tree.call
run!("sh", "-ec", ENV.fetch("COMMITKIN_SETUP")) unless ENV.fetch("COMMITKIN_SETUP", "").empty?
abort "Setup changed the installed target" unless installed_tree.call == before_setup
verify = <<~'RUBY'
  require "bundler"
  require "digest"
  require "json"
  name, root, installed_archive = ARGV
  specs = Bundler.load.specs
  gem = specs.find { |s| s.name == name } or abort "Test bundle excludes target gem"
  abort "Wrong gem selected" unless File.realpath(gem.full_gem_path) == File.realpath(root)
  # Setup can edit an installed gem's files without changing its spec, so their contents count too.
  # Path gems are the app's own code, and their directory also holds the per-attempt Gemfile.
  contents = lambda do |spec|
    next unless spec.source.is_a?(Bundler::Source::Rubygems) || spec.source.is_a?(Bundler::Source::Git)
    [ spec.full_gem_path, spec.extension_dir ].uniq.select { File.directory?(_1) }.flat_map do |dir|
      Dir.glob("**/*", File::FNM_DOTMATCH, base: dir).sort.filter_map do |entry|
        next if entry.split("/").include?(".git")
        file = File.join(dir, entry)
        if File.symlink?(file) then [ file, File.readlink(file) ]
        elsif File.file?(file) then [ file, Digest::SHA256.file(file).hexdigest ]
        end
      end
    end
  end
  deps = specs.reject { |s| s.name == name }.map { |s| [s.full_name, s.source.to_s, (s.source.revision if s.source.respond_to?(:revision)), contents.call(s)] }.sort_by(&:first)
  puts JSON.generate(installed: Digest::SHA256.file(installed_archive).hexdigest, dependencies: Digest::SHA256.hexdigest(JSON.generate(deps)))
RUBY
output, status = Open3.capture2("bundle", "exec", "ruby", "-e", verify, name, source, File.join(install_dir, "cache", package.spec.file_name))
abort "Could not verify the active bundle" unless status.success?
puts "COMMITKIN_BUNDLE " + JSON.generate(JSON.parse(output).merge("artifact" => artifact))
puts "COMMITKIN_TEST_START"
STDOUT.flush
exec(*JSON.parse(ENV.fetch("COMMITKIN_COMMAND")))
