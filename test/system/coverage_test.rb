require "application_system_test_case"

class CoverageTest < ApplicationSystemTestCase
  test "an organization admin registers a library and sees its coverage" do
    protection = ActionController::Base.allow_forgery_protection
    ActionController::Base.allow_forgery_protection = true
    user = users(:one)
    repo = repositories(:one)
    user.touch(:installations_synced_at)
    OmniAuth.config.test_mode = true
    OmniAuth.config.add_mock(:github, uid: user.github_id.to_s,
      info: { nickname: user.github_user.login, name: user.name, email: user.email, image: user.avatar_url },
      credentials: { token: user.github_access_token })
    stub_github_user(user)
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
    click_button "Create read-only CLI token"
    assert_text "Your read-only CLI token"
    assert_selector "code", text: /ck_[0-9a-f]{64}/
    click_link "Back to coverage"
    click_button "Revoke CLI token"
    assert_button "Create read-only CLI token"
  ensure
    OmniAuth.config.mock_auth[:github] = nil
    OmniAuth.config.test_mode = false
    ActionController::Base.allow_forgery_protection = protection
  end
end
