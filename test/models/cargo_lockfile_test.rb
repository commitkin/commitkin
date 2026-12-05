require "test_helper"

class CargoLockfileTest < ActiveSupport::TestCase
  def package(version: "1.2.0", source: CargoLockfile::REGISTRY)
    <<~TOML
      [[package]]
      name = "prices"
      version = "#{version}"
      #{%(source = "#{source}") if source}
      checksum = "#{"a" * 64}"
    TOML
  end

  def match(lock: package, manifest: "", ancestors: [])
    cargo = TomlRB.parse("[package]\nname = 'checkout'\n" + manifest)
    CargoLockfile.parse(lock, cargo, ancestors:).match("prices")
  end

  test "reports the published name of direct dependencies under aliases or target-specific tables" do
    assert_equal({ locked_version: "1.2.0", direct: false, discovery_issue: nil }, match)
    assert match(manifest: "[target.'cfg(unix)'.dev-dependencies]\nstore = { package = 'prices', version = '1' }")[:direct]
  end

  test "identifies ambiguous versions, Git and path sources, overrides and shared workspaces" do
    assert_equal "rust_multiple", match(lock: package + package(version: "1.0.0"))[:discovery_issue]
    assert_equal "rust_source", match(lock: package(source: "git+https://example.org/prices"))[:discovery_issue]
    assert_equal "rust_source", match(lock: package(source: nil))[:discovery_issue]
    assert_equal "rust_override", match(manifest: "[patch.crates-io]\nalias = { package = 'prices', path = '../fork' }")[:discovery_issue]
    parent = { "workspace" => { "members" => [ "apps/*" ], "exclude" => [ "standalone" ] } }
    assert_equal "rust_workspace", match(ancestors: [ [ parent, "apps/cart" ] ])[:discovery_issue]
    assert_nil match(ancestors: [ [ parent, "standalone" ] ])[:discovery_issue]
  end

  test "a workspace exclude covers every crate below the excluded path" do
    parent = { "workspace" => { "members" => [ "crates/*" ], "exclude" => [ "./crates/legacy/" ] } }
    assert_nil match(ancestors: [ [ parent, "crates/legacy/prices" ] ])[:discovery_issue]
    assert_equal "rust_workspace", match(ancestors: [ [ parent, "crates/legacy-tools" ] ])[:discovery_issue]
  end
end
