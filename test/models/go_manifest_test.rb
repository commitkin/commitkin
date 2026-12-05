require "test_helper"

class GoManifestTest < ActiveSupport::TestCase
  test "reads required versions, major suffixes, indirect markers and replacements" do
    manifest = GoManifest.parse(<<~MOD)
      module "example.org/app"
      go 1.27
      require example.org/price v1.0.0
      require (
        example.org/price/v2 v2.1.0 // indirect
      )
      replace (
        example.org/price => ../price
      )
    MOD
    assert_equal "example.org/app", manifest.name
    assert_equal({ locked_version: "v1.0.0", direct: true, discovery_issue: "go_replacement" }, manifest.match("example.org/price"))
    assert_equal({ locked_version: "v2.1.0", direct: false, discovery_issue: nil }, manifest.match("example.org/price/v2"))
    assert_equal "go_vendor", manifest.match("example.org/price/v2", vendor: true)[:discovery_issue]
    assert_equal "go_checksum", manifest.match("example.org/price/v2", checksum: false)[:discovery_issue]
    assert_nil manifest.match("example.org/price/v3")
    assert_nil GoManifest.parse("require (\nexample.org/price v1.0.0")
  end

  test "checks published module paths and handles quoted workspace members" do
    %w[example.org/Pricing/v12 gopkg.in/yaml.v3].each { |name| assert GoManifest.module_path?(name) }
    %w[example.org/prices/v1 example.org/prices/v02 example.org/../prices gopkg.in/yaml].each { |name| assert_not GoManifest.module_path?(name) }
    workspace = GoManifest.parse(%(go 1.27\nuse "./café app" // local), workspace: true)
    assert workspace.includes_module?("apps/go.work", "apps/café app/go.mod")
    assert_nil GoManifest.parse('module "example.org/\xZZ"')
  end
end
