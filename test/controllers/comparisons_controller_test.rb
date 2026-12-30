require "test_helper"

class ComparisonsControllerTest < ActionDispatch::IntegrationTest
  setup do
    @user = users(:one)
    @producer = repositories(:one)
    @library = create(:library, repository: @producer, name: "billing")
    sign_in_as @user
    stub_github_access(@user)
  end

  test "runs list newest first with an older-runs link past the first page" do
    stub_const(ComparisonsController, :PER_PAGE, 2) do
      comparisons = 3.times.map { create(:comparison, library: @library, status: "completed", completed_at: Time.current, conclusion: "success") }

      get comparisons_path
      assert_select "tbody tr", 2
      assert_select "tbody time[data-local=time-ago]", count: 2, text: / UTC\z/
      assert_select "a[href=?]", comparison_path(comparisons.last)
      older = css_select("a").find { it.text == I18n.t("comparisons.index.older") }

      get older["href"]
      assert_select "tbody tr", 1
      assert_select "a[href=?]", comparison_path(comparisons.first)
    end
  end

  test "an app maintainer sees runs of public packages their app tests as advisory" do
    app = create(:repository, github_installation: @producer.github_installation)
    producer = create(:repository)
    enrollment = create(:enrollment, producer:, app:)
    comparison = create(:comparison, library: create(:library, repository: producer))
    consumer = create(:consumer, :enabled, library: comparison.library, repository: app, enrollment:)
    create(:execution, kind: "comparison", comparison:, consumer:, advisory: true, candidate_sha: comparison.merge_sha)
    stub_github_access(@user, repositories: [ app ])

    get comparisons_path

    assert_select "a[href=?]", comparison_path(comparison)
    assert_select ".badge", I18n.t("comparisons.index.advisory")
  end

  test "approving a fork revision requires administrator access" do
    comparison = create(:comparison, library: @library, fork: true, status: "awaiting_approval")
    stub_github_organization_membership(@user, @producer.owner, role: "member")

    post comparison_approval_path(comparison)

    assert_redirected_to libraries_path
    assert_nil comparison.reload.fork_approved_at
  end

  test "a successful run states how many apps were and were not tested" do
    comparison = create(:comparison, library: @library, status: "completed", conclusion: "success", completed_at: Time.current)
    consumer = create(:consumer, :enabled, library: @library)
    create(:execution, kind: "comparison", comparison:, consumer:, status: "pass", finished_at: Time.current, candidate_sha: comparison.merge_sha)
    create(:consumer, library: @library)

    get comparison_path(comparison)

    assert_select "p", "#{I18n.t("checks.success", count: 1)} #{I18n.t("checks.untested", count: 1)}"
    assert_select ".recipe-badge-link", count: 0
  end

  test "a run page surfaces matched verified setup recipes on executions" do
    comparison = create(:comparison, library: @library, status: "completed", conclusion: "success", completed_at: Time.current)
    consumer = create(:consumer, :enabled, library: @library)
    create(:execution, kind: "comparison", comparison:, consumer:, status: "pass", finished_at: Time.current, candidate_sha: comparison.merge_sha)
    recipe = create(:setup_recipe, ecosystem: "ruby", consumer_repo: consumer.repository.full_name,
      base_pass_count: 42, median_runtime_s: 11.5, green_tests: [ "spec/checkout_spec.rb" ],
      upstream_packages: [ @library.name ])
    stub_github_access(@user, repositories: [ @producer, consumer.repository ])

    get comparison_path(comparison)

    assert_response :success
    assert_select "a.recipe-badge-link[href=?]", setup_recipe_path(recipe)
    assert_includes response.body, "42 passing tests"
    assert_includes response.body, "11.5s offline"
    assert_includes response.body, "spec/checkout_spec.rb"
  end

  test "a run of an invisible package is not found" do
    get comparison_path(create(:comparison, library: create(:library, repository: repositories(:two))))

    assert_response :not_found
  end

  test "a private run is hidden on the first request after repository access expires" do
    @producer.update!(private: true)
    comparison = create(:comparison, library: @library)
    with_memory_cache do
      get comparison_path(comparison)
      assert_response :success

      stub_github_access(@user, repositories: [], installations: [ @producer.github_installation ])
      travel User::Access::TTL + 1.second do
        get comparison_path(comparison)
        assert_response :not_found
      end
    end
  end
end
