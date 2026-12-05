require "test_helper"

class UvLockfileTest < ActiveSupport::TestCase
  test "uv resolves direct, grouped and transitive names and reports local sources" do
    lock = UvLockfile.parse(<<~TOML)
      version = 1
      [[package]]
      name = "checkout"
      source = {virtual = "."}
      dependencies = [{name = "acme-tools"}]
      [package.dev-dependencies]
      dev = [{name = "pytest"}]
      [[package]]
      name = "acme-tools"
      version = "2.1"
      source = {registry = "https://pypi.org/simple"}
      [[package]]
      name = "pytest"
      version = "8.0"
      source = {registry = "https://pypi.org/simple"}
      [[package]]
      name = "helper"
      version = "1"
      source = {editable = "../helper"}
    TOML
    assert lock.match("acme-tools")[:direct]
    assert lock.match("pytest")[:direct]
    assert_equal({ locked_version: "1", direct: false, discovery_issue: "python_source" }, lock.match("helper"))
    assert_equal "python_source", lock.match("acme-tools")[:discovery_issue]
  end

  test "a uv lock with only registry packages has no discovery issue" do
    lock = UvLockfile.parse(<<~TOML)
      version = 1
      [[package]]
      name = "checkout"
      source = {virtual = "."}
      dependencies = [{name = "acme-tools"}]
      [[package]]
      name = "acme-tools"
      version = "2.1"
      source = {registry = "https://pypi.org/simple"}
    TOML
    assert_equal({ locked_version: "2.1", direct: true, discovery_issue: nil }, lock.match("acme-tools"))
  end
end
