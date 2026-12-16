require "test_helper"

class FindingPatchTest < ActiveSupport::TestCase
  test "line numbers follow both sides of each hunk including blank lines and header-like code" do
    patch = FindingPatch.new(<<~DIFF)
      --- a/main.rb
      +++ b/main.rb
      @@ -2,2 +2,3 @@
         original
      --- before
      +++ after
      +
      @@ -10 +11 @@
       last
    DIFF

    file = patch.files.sole
    assert_equal "main.rb", file.path
    assert_equal [ 2, 1 ], [ file.additions, file.deletions ]
    assert_equal [
      [ :context, 2, 2, "  original" ],
      [ :deletion, 3, nil, "-- before" ],
      [ :addition, nil, 3, "++ after" ],
      [ :addition, nil, 4, "" ],
      [ :context, 10, 11, "last" ]
    ], file.lines.reject { it.kind == :hunk }.map(&:deconstruct)
  end

  test "multiple files including a new file start with their own line numbers" do
    patch = FindingPatch.new(<<~DIFF)
      diff --git a/new.rb b/new.rb
      new file mode 100644
      index 0000000..cb3399b
      --- /dev/null
      +++ b/new.rb
      @@ -0,0 +1 @@
      +first
      --- a/old.rb
      +++ b/old.rb
      @@ -14 +14,0 @@
      -last
    DIFF

    assert_equal %w[new.rb old.rb], patch.files.map(&:path)
    assert_equal [ nil, 1 ], patch.files.first.lines.last.deconstruct[1, 2]
    assert_equal [ 14, nil ], patch.files.last.lines.last.deconstruct[1, 2]
  end

  test "missing newline markers after either side of a change do not consume hunk lines" do
    marker = "\\ No newline at end of file"
    source = "--- a/min.js\n+++ b/min.js\n@@ -1 +1 @@\n-old\n#{marker}\n+new\n#{marker}\n"
    patch = FindingPatch.new(source)
    file = patch.files.sole

    assert_equal source, patch.source
    assert_equal [ 1, 1 ], [ file.additions, file.deletions ]
    assert_equal [
      [ :deletion, 1, nil, "old" ],
      [ :marker, nil, nil, marker ],
      [ :addition, nil, 1, "new" ],
      [ :marker, nil, nil, marker ]
    ], file.lines.drop(1).map(&:deconstruct)
  end

  test "unsupported metadata or truncated hunks leave the full original patch available" do
    valid = "--- a/example\n+++ b/example\n@@ -1 +1 @@\n-old\n+new\n"
    [ "Binary files differ", valid.delete_suffix("+new\n"), valid + "unexpected\n" ].each do |source|
      patch = FindingPatch.new(source)
      assert_empty patch.files
      assert_equal source, patch.source
    end
  end
end
