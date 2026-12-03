require "test_helper"

class ComposerLockfileTest < ActiveSupport::TestCase
  def match(manifest: {}, **attributes)
    entry = { name: "acme/prices", version: "v1.4", dist: { type: "zip", url: "https://example.org/pkg.zip", reference: "a" * 40 } }.merge(attributes)
    ComposerLockfile.parse({ packages: [], "packages-dev" => [ entry ] }.to_json, manifest.to_json).match("acme/prices")
  end

  test "matches locked development dependencies and reads directness from the root manifest" do
    assert_equal({ locked_version: "v1.4", direct: false, discovery_issue: nil }, match)
    %w[require require-dev].each { |key| assert match(manifest: { key => { "acme/prices" => "^1" } })[:direct] }
    assert_nil match(name: "acme/unrelated")
  end

  test "identifies providers, replacements, path targets and custom installers" do
    %w[provide replace].each do |key|
      result = match(name: "acme/substitute", key => { "acme/prices" => "1.0" })
      assert_equal [ "1.0", "php_substitute" ], result.values_at(:locked_version, :discovery_issue)
      assert_equal "php_substitute", match(manifest: { key => { "acme/prices" => "1" } })[:discovery_issue]
    end
    assert_equal "php_source", match(dist: { type: "path", url: "../prices" })[:discovery_issue]
    assert_equal "php_installer", match(type: "composer-plugin")[:discovery_issue]
    assert_nil ComposerLockfile.parse("{}", "{}")
    assert_nil ComposerLockfile.parse('{"packages": [{}]}', "{}")
    assert_nil ComposerLockfile.parse('{"packages": []}', "<<<<<<<")
  end
end
