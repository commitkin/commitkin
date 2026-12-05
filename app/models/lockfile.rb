require "pathname"

# A lockfile format discovery can read from a repository's default branch. Each subclass names
# the manifest that must sit beside its lockfile, the other files it reads, and how it parses
# them. Instances answer match(name) with the attributes a consumer records.
class Lockfile
  MANIFEST = nil

  # The default branch's files, read on demand and only once per blob.
  class Files
    def initialize(tree, &load)
      @tree, @load, @blobs = tree, load, {}
    end

    def include?(path)
      @tree.key?(path)
    end

    def paths
      @tree.keys.sort
    end

    def sha(path)
      @tree[path]
    end

    def read(path)
      (sha = @tree[path]) && (@blobs[sha] ||= @load.call(sha))
    end

    def directory?(path)
      @directories ||= @tree.keys.flat_map { |file| Pathname.new(file).dirname.ascend.map(&:to_s) }.to_set
      @directories.include?(path)
    end
  end

  def self.directory(path)
    path.delete_suffix(File.basename(path))
  end

  def self.discoverable?(path, files)
    !self::MANIFEST || files.include?(directory(path) + self::MANIFEST)
  end

  # The other files read for this lockfile, so a change to any of them triggers a rescan.
  def self.companions(_path, _files)
    {}
  end

  # Whether another lockfile beside this one takes precedence for an app nobody enrolled explicitly.
  def self.superseded?(_path, _files)
    false
  end

  def self.read(_path, contents, _files)
    parse(contents)
  end
end
