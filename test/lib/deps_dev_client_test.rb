require "test_helper"

class DepsDevClientTest < ActiveSupport::TestCase
  test "fetches dependent counts and sample dependents from deps.dev" do
    stub_request(:get, "https://api.deps.dev/v3/systems/go/packages/github.com%2Fspf13%2Fcobra/versions/v1.8.0:dependents")
      .to_return_json(body: {
        dependentCount: 420,
        directDependentCount: 150,
        indirectDependentCount: 270,
        sampleDependents: [
          { versionKey: { system: "GO", name: "github.com/cli/cli/v2", version: "v2.50.0" } },
          { versionKey: { system: "GO", name: "k8s.io/kubectl", version: "v0.30.0" } }
        ]
      })

    result = DepsDevClient.new.dependents("github.com/spf13/cobra", "v1.8.0")

    assert_equal 420, result.dependent_count
    assert_equal 150, result.direct_dependent_count
    assert_equal 270, result.indirect_dependent_count
    assert_equal [
      { module: "github.com/cli/cli/v2", version: "v2.50.0" },
      { module: "k8s.io/kubectl", version: "v0.30.0" }
    ], result.sample_dependents
  end

  test "returns zeroed dependents when deps.dev returns 404 or fails" do
    stub_request(:get, "https://api.deps.dev/v3/systems/go/packages/example.org%2Fmissing/versions/v1.0.0:dependents")
      .to_return(status: 404)

    result = DepsDevClient.new.dependents("example.org/missing", "v1.0.0")

    assert_equal 0, result.dependent_count
    assert_empty result.sample_dependents
  end
end
