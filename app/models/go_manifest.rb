require "pathname"
require "strscan"

# Reads discovery metadata without resolving modules or executing repository code.
class GoManifest
  attr_reader :name

  def self.module_path?(name)
    return false unless name.is_a?(String) && name.match?(%r{\A[a-z0-9][a-z0-9.-]*\.[a-z0-9-]+(?:/[A-Za-z0-9_~-][A-Za-z0-9_~.-]*)*\z})
    return false if name.split("/").any? { |part| part.end_with?(".") || part.match?(/\A(?:con|prn|aux|nul|com[1-9]|lpt[1-9])(?:\.|\z)/i) || part.split(".").first.match?(/~\d+\z/) }
    return name.match?(/\.v(?:0|[1-9]\d*)(?:-unstable)?\z/) if name.start_with?("gopkg.in/")
    !name.match?(%r{/v[\d.]+\z}) || name.match?(%r{/v(?:[2-9]|[1-9]\d+)\z})
  end

  def self.parse(contents, workspace: false)
    manifest = new(contents)
    manifest if workspace || manifest.name.present?
  rescue ArgumentError
    nil
  end

  def self.discovery_files(tree)
    tree.each_with_object({}) do |(path, sha), files|
      if %w[go.work go.sum].include?(File.basename(path))
        files[path] = sha
      end
      if (vendor = path[%r{\A(?:.*/)?vendor(?=/)}])
        files[vendor] = true
      end
    end
  end

  def initialize(contents)
    @requires = {}
    @replacements = []
    @uses = []
    block = nil
    text = contents.dup.force_encoding(Encoding::UTF_8)
    raise ArgumentError unless text.valid_encoding?
    text.each_line do |line|
      scanner = StringScanner.new(line)
      words = []
      until scanner.eos?
        next if scanner.scan(/\s+/)
        break if scanner.scan(%r{//})
        token = scanner.scan(%r{"(?:\\.|[^"\\])*"|[()]|(?:[^\s()"/]|/(?!/))+})
        raise ArgumentError unless token
        words << unquote(token)
      end
      comment = scanner.rest
      next if words.empty?
      if words == [ ")" ]
        raise ArgumentError unless block
        block = nil
        next
      end
      directive = block || words.shift
      if words == [ "(" ]
        raise ArgumentError if block
        block = directive
        next
      end
      case directive
      when "module"
        raise ArgumentError unless words.one? && @name.nil?
        @name = words.first
      when "go" then @version = words.first
      when "require"
        raise ArgumentError unless words.size == 2
        @requires[words.first] = [ words.second, !comment.strip.match?(/\Aindirect\b/) ]
      when "replace" then @replacements << words.first
      when "use"
        raise ArgumentError unless words.one?
        @uses << words.first
      end
    end
    raise ArgumentError if block
  end

  def self.workspace_paths(manifest)
    (Pathname.new(manifest).dirname.ascend.to_a + [ Pathname.new(".") ]).uniq.map { |dir| dir.join("go.work").cleanpath.to_s }
  end

  def includes_module?(workspace, manifest)
    root = Pathname.new(workspace).dirname
    @uses.any? { |path| root.join(path, "go.mod").cleanpath.to_s == manifest }
  end

  def match(target, workspace: false, vendor: false, checksum: true)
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
    raise ArgumentError, "invalid quoted Go directive"
  end
end
