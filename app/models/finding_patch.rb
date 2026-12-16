class FindingPatch
  Line = Data.define(:kind, :before, :after, :text)
  Change = Data.define(:path, :lines) do
    def additions
      lines.count { it.kind == :addition }
    end

    def deletions
      lines.count { it.kind == :deletion }
    end
  end

  attr_reader :source, :files

  def initialize(source)
    @source = source
    @files = parse(source.lines(chomp: true))
  end

  private

  # Show the entire original diff if any file or hunk is unsupported.
  def parse(lines)
    files = []
    until lines.empty?
      lines.shift if lines.first.start_with?("diff --git ")
      lines.shift if lines.first&.start_with?("new file mode ")
      lines.shift if lines.first&.start_with?("index ")
      before, after = lines.shift(2)
      return [] unless after&.start_with?("+++ b/")

      path = after.delete_prefix("+++ b/")
      return [] unless path.present? && [ "--- a/#{path}", "--- /dev/null" ].include?(before)

      rows = []
      while lines.first&.start_with?("@@")
        return [] unless read_hunk(lines, rows)
      end
      return [] if rows.empty?

      files << Change.new(path, rows)
    end
    files
  end

  def read_hunk(lines, rows)
    header = lines.shift
    match = /\A@@ -(\d+)(?:,(\d+))? \+(\d+)(?:,(\d+))? @@/.match(header)
    return unless match

    before = match[1].to_i
    after = match[3].to_i
    old_end = before + (match[2] || 1).to_i
    new_end = after + (match[4] || 1).to_i
    rows << Line.new(:hunk, nil, nil, header)
    while before < old_end || after < new_end
      line = lines.shift or return
      case line[0]
      when " "
        rows << Line.new(:context, before, after, line[1..])
        before += 1
        after += 1
      when "+"
        rows << Line.new(:addition, nil, after, line[1..])
        after += 1
      when "-"
        rows << Line.new(:deletion, before, nil, line[1..])
        before += 1
      else
        return
      end
      if lines.first == "\\ No newline at end of file"
        rows << Line.new(:marker, nil, nil, lines.shift)
      end
    end
    before == old_end && after == new_end
  end
end
