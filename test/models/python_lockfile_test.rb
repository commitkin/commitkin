require "test_helper"

class PythonLockfileTest < ActiveSupport::TestCase
  test "hashed pip pins keep normalized names, markers and unknown relationships" do
    text = <<~PINS
      Acme.Tools[fast]==2.1; python_version >= "3.11" \\
        --hash=sha256:#{"a" * 64} \\
        --hash=sha256:#{"b" * 64}
      # via checkout
    PINS
    assert_equal({ locked_version: "2.1", direct: nil, discovery_issue: nil }, PythonLockfile.pip(text).match("acme-tools"))
    manifest = %([project]\ndependencies = ["ACME-tools>=2"]\n)
    assert PythonLockfile.pip(text, manifest:).match("acme-tools")[:direct]
    assert_equal false, PythonLockfile.pip(text, manifest: %([project]\ndependencies = []\n)).match("acme-tools")[:direct]
    assert_equal "python_pins", PythonLockfile.pip(text + "pytest>=8").match("acme-tools")[:discovery_issue]
  end

  test "pip markers the runner cannot install are reported as unpinned" do
    text = %(acme-tools==2.1 ; extra == "a@b" --hash=sha256:#{"a" * 64}\n)

    assert_equal "python_pins", PythonLockfile.pip(text).match("acme-tools")[:discovery_issue]
  end

  test "uv resolves direct, grouped and transitive names and reports local sources" do
    lock = PythonLockfile.uv(<<~TOML)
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
    lock = PythonLockfile.uv(<<~TOML)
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
