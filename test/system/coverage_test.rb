require "application_system_test_case"

class CoverageTest < ApplicationSystemTestCase
  setup do
    @forgery_protection = ActionController::Base.allow_forgery_protection
    ActionController::Base.allow_forgery_protection = true
    OmniAuth.config.test_mode = true
  end

  teardown do
    OmniAuth.config.mock_auth[:github] = nil
    OmniAuth.config.test_mode = false
    ActionController::Base.allow_forgery_protection = @forgery_protection
  end

  test "an organization admin registers a library and sees its coverage" do
    user = users(:one)
    repo = repositories(:one)
    mock_github_login(user)
    stub_visible_repositories
    stub_github_organization_membership(user, repo.owner, role: "admin")
    visit root_path
    assert_selector "h1", text: "Test your gem changes against the apps that use them."
    click_link "Set up coverage"
    click_button "Sign in with GitHub"
    select repo.name, from: "Library repository"
    fill_in "Gem name", with: "billing"
    fill_in "Gemspec path", with: "billing.gemspec"
    click_button "Register library"
    assert_selector "h3", text: "billing"
    assert_text "No matching consumer lockfiles found yet."
    stub_request(:get, "https://api.github.com/users/downstream-team").to_return_json(body: { id: 12345, login: "downstream-team" })
    fill_in "GitHub owner or public owner/repository", with: "downstream-team"
    click_button "Invite a consumer"
    assert_text "Consumer owner · downstream-team"
    assert_text "Waiting for the app maintainer to accept the sharing terms."
    click_button "Disconnect enrollment"
    assert_current_path installations_path
    click_button "Create read-only CLI token"
    assert_text "Your read-only CLI token"
    assert_selector "code", text: /ck_[0-9a-f]{64}/
    click_link "Back to coverage"
    click_button "Revoke CLI token"
    assert_button "Create read-only CLI token"
  end

  test "a private app accepts fork testing and only the producer can approve the displayed revision" do
    maintainer = users(:one)
    producer = repositories(:one)
    library = create(:library, repository: producer, name: "billing")
    owner = create(:user)
    installation = create(:github_installation, account: owner.github_user)
    create(:user_github_installation, user: owner, github_installation: installation, role: "admin")
    app = create(:repository, private: true, github_installation: installation)
    stub_visible_repositories(maintainer, repositories: [ producer ])
    stub_visible_repositories(owner, repositories: [ app ])
    stub_github_organization_membership(maintainer, producer.owner, role: "admin")
    stub_request(:get, "https://api.github.com/users/#{app.owner}").to_return_json(body: { id: owner.github_id, login: app.owner })
    invitation = Enrollment.invite!(library, app.owner)

    mock_github_login(owner)
    visit enrollment_path(invitation)
    click_button "Sign in with GitHub"
    assert_text "Your app pays for its GitHub Actions usage."
    select app.full_name, from: "Consumer repository"
    check "Allow fork PRs after a gem maintainer approves each revision"
    click_button "Confirm app and sharing settings"
    assert_text "App maintainer approved."
    assert_checked_field "Allow fork PRs after a gem maintainer approves each revision"
    assert_no_button "Approve this consumer"
    create(:consumer, :enabled, library: library, repository: app, enrollment: invitation.reload)

    base, head, merge = Array.new(3) { generate(:git_sha) }
    pr = { state: "open", draft: false, mergeable: true, merge_commit_sha: merge,
      base: { ref: producer.default_branch, sha: base, repo: { id: producer.github_id } },
      head: { sha: head, repo: { id: 900 } } }
    stub_github_installation_token(producer.github_installation)
    api = "https://api.github.com/repos/#{producer.full_name}"
    stub_request(:get, "#{api}/pulls/31").to_return_json(body: pr)
    stub_request(:get, "#{api}/commits/#{merge}").to_return_json(body: { parents: [ { sha: base }, { sha: head } ] })
    CompatibilityRun.refresh(library, 31)
    run = library.compatibility_runs.sole
    assert_empty run.executions

    using_session(:producer) do
      mock_github_login(maintainer)
      visit enrollment_path(invitation)
      click_button "Sign in with GitHub"
      assert_text "Consumer owner · #{app.owner}"
      assert_no_text app.name
      visit compatibility_run_path(run)
      assert_text "Base #{base.first(10)} · PR head #{head.first(10)}"
      click_button "Approve this fork revision"
      assert_text "1 private app · Waiting"
      assert_no_button "Approve this fork revision"
      assert_no_text app.name
    end

    visit compatibility_run_path(run)
    assert_selector "h2", text: app.name
    assert_no_button "Approve this fork revision"
    assert_equal merge, run.executions.sole.candidate_sha
  end

  private

  def mock_github_login(user)
    user.touch(:installations_synced_at)
    OmniAuth.config.add_mock(:github, uid: user.github_id.to_s,
      info: { nickname: user.github_user.login, name: user.name, email: user.email, image: user.avatar_url },
      credentials: { token: user.github_access_token })
    stub_github_user(user)
  end
end
