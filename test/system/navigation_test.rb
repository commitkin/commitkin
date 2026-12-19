require "application_system_test_case"

class NavigationTest < ApplicationSystemTestCase
  PUBLIC_LINKS = [ "Why?", "Findings", "Agents & CLI", "Docs" ]
  SIGNED_IN_LINKS = [ "Packages", "Runs", "Enrollments", "Agents & CLI", "Docs" ]

  # System tests share one browser session, so set the phone viewport for each test.
  setup { page.current_window.resize_to(390, 844) }

  test "signed-in navigation separates the workspace from resources and keeps public reading in the footer" do
    user = users(:one)
    stub_github_access(user)
    stub_github_organization_membership(user, github_installations(:one).account.login)
    sign_in_via_github(user)

    find("button[aria-controls=site-menu]").click
    assert_header_order [ *SIGNED_IN_LINKS, "Account settings", "Sign out" ]
    within("#site-menu") { click_link "Enrollments" }
    assert_current_path enrollments_path
    assert_selector "main h1", text: "Enrollments"

    page.current_window.resize_to(768, 1024)
    find("button[aria-controls=site-menu]").click
    assert_selector "#site-menu a[aria-current=page]", text: "Enrollments"
    assert_header_order [ *SIGNED_IN_LINKS, "Account settings", "Sign out" ]

    [ 960, 1024, 1280 ].each do |width|
      page.current_window.resize_to(width, 800)
      assert_header_order [ *SIGNED_IN_LINKS, "Your account" ]
      assert_selector ".site-header__desktop a[aria-current=page]", text: "Enrollments"
      assert_header_fits
    end
    within("footer") do
      assert_link "Why?", href: why_path
      assert_link "Findings", href: findings_path
    end

    page.current_window.resize_to(390, 844)
    assert_selector "button[aria-controls=site-menu][aria-expanded=false]"
    assert_no_selector "#site-menu"
  end

  test "the account dropdown supports keyboard navigation, dismissal and sign out" do
    user = users(:one)
    stub_github_access(user)
    stub_github_organization_membership(user, github_installations(:one).account.login)
    page.current_window.resize_to(960, 800)
    sign_in_via_github(user)

    toggle = find("button[aria-controls=account-menu]")
    assert_no_selector "#account-menu"
    toggle.send_keys(:enter)
    assert_equal "true", toggle["aria-expanded"]
    assert_selector "#account-menu", text: "@#{user.login}"
    toggle.send_keys(:tab)
    assert_selector "#account-menu a:focus", text: "Account settings"
    find(":focus").send_keys(:escape)
    assert_selector "button[aria-controls=account-menu][aria-expanded=false]:focus"

    toggle.click
    find("main h1").click
    assert_no_selector "#account-menu"

    toggle.click
    within("#account-menu") { click_button "Sign out" }
    assert_current_path new_session_path
    assert_header_order [ *PUBLIC_LINKS, "Sign in" ]
  end

  test "a visitor can open the essay directly from the mobile menu by keyboard" do
    visit root_path
    find("button[aria-controls=site-menu]").click
    assert_header_order [ *PUBLIC_LINKS, "Sign in" ]
    within("#site-menu") { find_link("Why?").send_keys(:enter) }
    assert_current_path why_path
    assert_selector "table th", text: "With the change reverted"
    [ 390, 640, 1280 ].each do |width|
      page.current_window.resize_to(width, 844)
      assert_header_fits
      assert page.evaluate_script("document.documentElement.scrollWidth <= window.innerWidth")
    end
    assert_header_order [ *PUBLIC_LINKS, "Sign in" ]
    assert_equal [ "Why?", "Findings", "Agents & CLI", "Documentation", "Source code", "Setup help", "Privacy" ], all("footer nav a").map(&:text)
    find_link("more examples").send_keys(:enter)
    assert_current_path findings_path
  end

  test "the mobile menu reports its state and closes with Escape" do
    visit root_path

    toggle = find("button[aria-controls=site-menu]")
    assert_equal "false", toggle["aria-expanded"]
    assert_no_selector "#site-menu", visible: true

    toggle.click
    assert_equal "true", toggle["aria-expanded"]
    within("#site-menu") { assert_link I18n.t("navigation.cli") }

    toggle.send_keys(:escape)
    assert_equal "false", toggle["aria-expanded"]
    assert_no_selector "#site-menu", visible: true
  end

  test "the skip link is the first tab stop and targets focusable main content" do
    visit root_path

    find("body").send_keys(:tab)
    assert_equal I18n.t("layouts.skip"), page.evaluate_script("document.activeElement.textContent").strip
    assert_equal "#main", page.evaluate_script("document.activeElement.getAttribute('href')")
    assert_selector "main#main[tabindex='-1']"
  end

  test "the current section is marked in the navigation" do
    RunnerRelease.stub(:digests, {}) do
      visit cli_path

      within("#site-menu", visible: :all) do
        assert_selector "a[aria-current=page]", text: I18n.t("navigation.cli"), visible: :all
      end
    end
  end

  private

  def assert_header_order(expected)
    controls = all(".site-header__desktop a, .site-header__desktop button, #site-menu a, #site-menu button")
    assert_equal expected, controls.map { |control| control["aria-label"] || control.text }
  end

  def assert_header_fits
    assert page.evaluate_script(<<~JS), "Navigation and account controls must fit in the header"
      document.fonts.ready.then(() => {
        const bar = document.querySelector(".site-header__bar")
        return bar.scrollHeight <= bar.clientHeight && bar.scrollWidth <= bar.clientWidth
      })
    JS
  end
end
