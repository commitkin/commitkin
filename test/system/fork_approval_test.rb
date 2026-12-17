require "application_system_test_case"

class ForkApprovalTest < ApplicationSystemTestCase
  setup do
    @maintainer = users(:one)
    @producer = repositories(:one)
    @library = create(:library, repository: @producer, name: "billing")
    @owner = users(:two)
    @app = create(:repository, private: true, github_installation: personal_installation(@owner))
    enrollment = create(:enrollment, producer: @producer, app: @app, allow_forks: true)
    create(:consumer, :enabled, library: @library, repository: @app, enrollment:)
    stub_github_access(@maintainer, repositories: [ @producer ])
    stub_github_access(@owner, repositories: [ @app ])
    stub_github_organization_membership(@maintainer, @producer.owner, role: "admin")

    @base, @head, @merge = Array.new(3) { generate(:git_sha) }
    stub_github_installation_token(@producer.github_installation)
    api = "https://api.github.com/repos/#{@producer.full_name}"
    stub_request(:get, "#{api}/pulls/31").to_return_json(body: { state: "open", draft: false, mergeable: true, merge_commit_sha: @merge,
      base: { ref: @producer.default_branch, sha: @base, repo: { id: @producer.github_id } }, head: { sha: @head, repo: { id: 900 } } })
    stub_request(:get, "#{api}/commits/#{@merge}").to_return_json(body: { parents: [ { sha: @base }, { sha: @head } ] })
    @comparison = Comparison.refresh(@library, 31)
  end

  test "only the package maintainer approves the exact fork revision, and the app keeps its details private" do
    sign_in_via_github(@maintainer)
    visit comparison_path(@comparison)
    assert_text I18n.t("comparisons.show.approval.body", base: @base.first(10), head: @head.first(10))
    click_button I18n.t("comparisons.show.approval.submit")
    assert_text I18n.t("comparisons.approvals.create.approved"), wait: 5
    assert_text I18n.t("checks.private_apps", count: 1, outcome: I18n.t("coverage_states.pending"))
    assert_no_button I18n.t("comparisons.show.approval.submit")
    assert_no_text @app.name
    assert_equal @merge, @comparison.executions.sole.candidate_sha

    using_session(:owner) do
      sign_in_via_github(@owner)
      visit comparison_path(@comparison)
      assert_selector "h3", text: @app.full_name
      assert_no_button I18n.t("comparisons.show.approval.submit")
    end
  end
end
