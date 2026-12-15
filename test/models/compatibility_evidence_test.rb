require "test_helper"

class CompatibilityEvidenceTest < ActiveSupport::TestCase
  test "matching digests with different dependency schemas do not establish stable dependencies" do
    legacy = JSON.parse(file_fixture("runner-verdicts.json").read).fetch("attempts").fetch("pass")
    current = legacy.merge("dependency_schema" => "rubygems-v2")
    report = CompatibilityEvidence.new("base" => [ legacy ], "candidate" => [ current ])
    assert_equal [ "incomplete", "dependencies_changed" ], report.verdict

    malformed = current.merge("dependency_schema" => [ "rubygems-v2" ])
    assert_empty CompatibilityEvidence.new("base" => [ malformed ], "candidate" => [ malformed ]).attempts
  end

  test "numeric fingerprints cannot be serialized as verified package evidence" do
    pass = JSON.parse(file_fixture("runner-verdicts.json").read).fetch("attempts").fetch("pass")
    numeric = pass.merge("dependencies" => 10**63)
    report = CompatibilityEvidence.new("base" => [ numeric ], "candidate" => [ numeric ])

    assert_equal [ "incomplete", "setup_error" ], report.verdict
    assert_empty report.attempts
  end

  test "grades the shared runner evidence cases" do
    fixture = JSON.parse(file_fixture("runner-verdicts.json").read)
    fixture.fetch("cases").each do |example|
      payload = example.slice("base", "candidate").transform_values do |names|
        names.map { |name| fixture.fetch("attempts").fetch(name) }
      end
      assert_equal [ example.fetch("verdict"), example.fetch("reason").presence ], CompatibilityEvidence.new(payload).verdict, example.fetch("name")
    end
  end
end
