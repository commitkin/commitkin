require "test_helper"

class DepsDevClientTest < ActiveSupport::TestCase
  test "fetches source repo, stars, forks, and OpenSSF Scorecard metadata from deps.dev v3" do
    stub_request(:get, "https://api.deps.dev/v3/systems/go/packages/go.uber.org%2Fzap/versions/v1.27.0")
      .to_return_json(body: {
        versionKey: { system: "GO", name: "go.uber.org/zap", version: "v1.27.0" },
        relatedProjects: [
          { projectKey: { id: "github.com/uber-go/zap" }, relationType: "SOURCE_REPO" }
        ]
      })
    stub_request(:get, "https://api.deps.dev/v3/projects/github.com%2Fuber-go%2Fzap")
      .to_return_json(body: {
        starsCount: 22_000,
        forksCount: 1_450,
        scorecard: { overallScore: 7.8 }
      })

    result = DepsDevClient.new.module_metadata("go.uber.org/zap", "v1.27.0")

    assert_equal "uber-go/zap", result.source_repo
    assert_equal 22_000, result.stars_count
    assert_equal 1_450, result.forks_count
    assert_equal 7.8, result.scorecard_score
  end

  test "returns empty metadata when deps.dev returns 404" do
    stub_request(:get, "https://api.deps.dev/v3/systems/go/packages/example.org%2Fmissing/versions/v1.0.0")
      .to_return(status: 404)

    result = DepsDevClient.new.module_metadata("example.org/missing", "v1.0.0")

    assert_nil result.source_repo
    assert_equal 0, result.stars_count
    assert_equal 0.0, result.scorecard_score
  end
end
