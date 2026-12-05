require "pathname"
require "strscan"

# Reads discovery metadata without resolving modules or executing repository code.
class GoManifest < Lockfile
  Invalid = Class.new(StandardError)

  attr_reader :name

  def self.module_path?(name)
    return false unless name&.match?(%r{\A[a-z0-9][a-z0-9.-]*\.[a-z0-9-]+(?:/[A-Za-z0-9_~-][A-Za-z0-9_~.-]*)*\z})
    return false if name.split("/").any? { |part| part.end_with?(".") || part.match?(/\A(?:con|prn|aux|nul|com[1-9]|lpt[1-9])(?:\.|\z)/i) || part.split(".").first.match?(/~\d+\z/) }
    return name.match?(/\.v(?:0|[1-9]\d*)(?:-unstable)?\z/) if name.start_with?("gopkg.in/")
    !name.match?(%r{/v[\d.]+\z}) || name.match?(%r{/v(?:[2-9]|[1-9]\d+)\z})
  end

  def self.parse(contents, workspace: false)
    manifest = new(contents)
    manifest if workspace || manifest.name.present?
  rescue Invalid
    nil
  end

  # go.work files that may use the module, its go.sum, and a vendor directory beside it.
  def self.companions(path, files)
    vendor = directory(path) + "vendor"
    found = [ *workspace_paths(path), directory(path) + "go.sum" ].filter_map { [ it, files.sha(it) ] if files.include?(it) }.to_h
    files.directory?(vendor) ? found.merge(vendor => true) : found
  end

  def self.read(path, contents, files)
    manifest = parse(contents)
    return unless manifest
    workspace = workspace_paths(path).any? do |work|
      next false unless files.include?(work)
      used_by = parse(files.read(work), workspace: true)
      # A go.work that can't be read is treated as one that uses the module.
      used_by.nil? || used_by.includes_module?(work, path)
    end
    dir = directory(path)
    manifest.with_discovery(workspace:, vendor: files.directory?(dir + "vendor"), checksum: files.include?(dir + "go.sum"))
  end

  def self.workspace_paths(manifest)
    (Pathname.new(manifest).dirname.ascend.to_a + [ Pathname.new(".") ]).uniq.map { |dir| dir.join("go.work").cleanpath.to_s }
  end

  def initialize(contents)
    @workspace, @vendor, @checksum = false, false, true
    @requires = {}
    @replacements = []
    @uses = []
    block = nil
    text = contents.dup.force_encoding(Encoding::UTF_8)
    raise Invalid unless text.valid_encoding?
    text.each_line do |line|
      scanner = StringScanner.new(line)
      words = []
      until scanner.eos?
        next if scanner.scan(/\s+/)
        break if scanner.scan(%r{//})
        token = scanner.scan(%r{"(?:\\.|[^"\\])*"|[()]|(?:[^\s()"/]|/(?!/))+})
        raise Invalid unless token
        words << unquote(token)
      end
      comment = scanner.rest
      next if words.empty?
      if words == [ ")" ]
        raise Invalid unless block
        block = nil
        next
      end
      directive = block || words.shift
      if words == [ "(" ]
        raise Invalid if block
        block = directive
        next
      end
      case directive
      when "module"
        raise Invalid unless words.one? && @name.nil?
        @name = words.first
      when "go" then @version = words.first
      when "require"
        raise Invalid unless words.size == 2
        @requires[words.first] = [ words.second, !comment.strip.match?(/\Aindirect\b/) ]
      when "replace" then @replacements << words.first
      when "use"
        raise Invalid unless words.one?
        @uses << words.first
      end
    end
    raise Invalid if block
  end

  def includes_module?(workspace, manifest)
    root = Pathname.new(workspace).dirname
    @uses.any? { |path| root.join(path, "go.mod").cleanpath.to_s == manifest }
  end

  # Records what the repository around this go.mod says about how it resolves modules.
  def with_discovery(workspace:, vendor:, checksum:)
    @workspace, @vendor, @checksum = workspace, vendor, checksum
    self
  end

  def match(target, workspace: @workspace, vendor: @vendor, checksum: @checksum)
    version, direct = @requires[target]
    return unless version
    issue = if workspace
      "go_workspace"
    elsif vendor && @version.to_s.match?(/\A\d+\.\d+(?:\.\d+)?\z/) && Gem::Version.new(@version) >= Gem::Version.new("1.14")
      "go_vendor"
    elsif @replacements.include?(target)
      "go_replacement"
    elsif !checksum
      "go_checksum"
    end
    { locked_version: version, direct:, discovery_issue: issue }
  end

  private

  def unquote(token)
    return token unless token.start_with?('"')
    return token[1...-1] unless token.include?("\\")
    token.undump
  rescue RuntimeError
    raise Invalid, "invalid quoted Go directive"
  end
end
