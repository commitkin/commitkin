require "test_helper"

class NpmLockfileTest < ActiveSupport::TestCase
  test "matches scoped transitive packages in version 2 and 3 lockfiles" do
    [ 2, 3 ].each do |version|
      packages = { "" => {}, "node_modules/parent/node_modules/@org/tool" => registry_entry }
      lock = parse(version, packages)
      assert_equal({ locked_version: "1.0.1", direct: false, discovery_issue: nil }, lock.match("@org/tool"))
      assert_nil lock.match("tool")
      assert_nil parse(1, packages)
    end
  end

  test "identifies aliases, workspaces and ambiguous installed copies" do
    assert_equal "npm_alias", parse(3, { "" => {}, "node_modules/other" => registry_entry.merge(name: "tool") }).match("tool")[:discovery_issue]
    assert_equal "npm_workspace", parse(3, { "" => { workspaces: [ "apps/*" ] }, "node_modules/tool" => registry_entry }).match("tool")[:discovery_issue]
    assert_equal "npm_multiple_copies", parse(3, { "" => {}, "node_modules/tool" => registry_entry, "node_modules/app/node_modules/tool" => registry_entry }).match("tool")[:discovery_issue]
  end

  private

  def registry_entry
    { version: "1.0.1", resolved: "https://registry.npmjs.org/tool/-/tool-1.0.1.tgz", integrity: "sha512-fixture" }
  end

  def parse(version, packages)
    NpmLockfile.parse({ lockfileVersion: version, packages: packages }.to_json)
  end
end
