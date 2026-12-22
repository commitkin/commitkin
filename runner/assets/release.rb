require "bundler"
require "json"

name, target = ARGV
version = Gem::Version.new(target)
lock = Bundler::LockfileParser.new(File.read("Gemfile.lock"))
versions = lock.specs.filter_map { |spec| spec.version.to_s if spec.name == name }.uniq
if versions.empty?
  puts JSON.generate(reason: "Target is absent from the locked bundle")
  exit
end

blockers = []
check = lambda do |parent, dependency, kind|
  if dependency.name == name && !dependency.requirement.satisfied_by?(version)
    blockers << { parent: parent, requirement: dependency.requirement.to_s, kind: kind }
  end
end

lock.dependencies.each_value { |dependency| check.call("Gemfile", dependency, "direct") }
lock.specs.each do |spec|
  spec.dependencies.each { |dependency| check.call(spec.full_name, dependency, "transitive") }
end
puts JSON.generate(from: versions.join(", "), blockers: blockers.uniq)
