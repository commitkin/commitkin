require "test_helper"

class Comparison::AdvisoryTest < ActiveSupport::TestCase
  setup do
    @producer = repositories(:one)
    @library = create(:library, repository: @producer)
    @comparison = create(:comparison, library: @library)
  end

  test "private apps are only counted by outcome" do
    app = create(:repository, private: true)
    execute(app, "regression")

    advisory = Comparison::Advisory.new(@comparison)

    assert_empty advisory.public_results
    assert_equal({ "regression" => 1 }, advisory.private_counts)
  end

  test "a public app is named only while GitHub still reports it as public" do
    app = create(:repository, private: false)
    execute(app, "pass")
    stub_github_installation_token(app.github_installation)
    lookup = stub_request(:get, "https://api.github.com/repos/#{app.full_name}")
      .to_return_json(body: { id: app.github_id, owner: { id: app.github_installation.account.github_id }, archived: false, visibility: "public" })
    assert_equal [ app ], Comparison::Advisory.new(@comparison, fresh: true).public_results.map(&:repository)

    lookup.to_return_json(body: { id: app.github_id, owner: { id: app.github_installation.account.github_id }, archived: false, visibility: "private" })
    assert_empty Comparison::Advisory.new(@comparison, fresh: true).public_results
  end

  test "an unapproved fork shows only the approval notice" do
    @comparison.update!(fork: true, status: "awaiting_approval")

    assert_equal :approval, Comparison::Advisory.new(@comparison).notice
  end

  private

  def execute(app, status)
    enrollment = create(:enrollment, producer: @producer, app:)
    consumer = create(:consumer, :enabled, library: @library, repository: app, enrollment:)
    create(:execution, kind: "comparison", comparison: @comparison, consumer:, advisory: true, status:, finished_at: Time.current, candidate_sha: @comparison.merge_sha)
  end
end
