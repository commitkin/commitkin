require "test_helper"

class PipRequirementsTest < ActiveSupport::TestCase
  test "hashed pip pins keep normalized names, markers and unknown relationships" do
    text = <<~PINS
      Acme.Tools[fast]==2.1; python_version >= "3.11" \\
        --hash=sha256:#{"a" * 64} \\
        --hash=sha256:#{"b" * 64}
      # via checkout
    PINS
    assert_equal({ locked_version: "2.1", direct: nil, discovery_issue: nil }, PipRequirements.parse(text).match("acme-tools"))
    manifest = %([project]\ndependencies = ["ACME-tools>=2"]\n)
    assert PipRequirements.parse(text, manifest:).match("acme-tools")[:direct]
    assert_equal false, PipRequirements.parse(text, manifest: %([project]\ndependencies = []\n)).match("acme-tools")[:direct]
    assert_equal "python_pins", PipRequirements.parse(text + "pytest>=8").match("acme-tools")[:discovery_issue]
  end

  test "pip markers the runner cannot install are reported as unpinned" do
    text = %(acme-tools==2.1 ; extra == "a@b" --hash=sha256:#{"a" * 64}\n)

    assert_equal "python_pins", PipRequirements.parse(text).match("acme-tools")[:discovery_issue]
  end

  test "a pyproject.toml beside the requirements that isn't valid TOML makes them unreadable" do
    text = %(acme-tools==2.1 --hash=sha256:#{"a" * 64}\n)

    assert_raises(TomlRB::Error) { PipRequirements.parse(text, manifest: "[tool.uv.workspace\n") }
  end
end
