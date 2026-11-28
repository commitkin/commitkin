require "test_helper"

class CompatibilityEvidenceTest < ActiveSupport::TestCase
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
