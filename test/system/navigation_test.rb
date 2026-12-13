require "application_system_test_case"

class NavigationTest < ApplicationSystemTestCase
  # System tests share one browser session, so set the phone viewport for each test.
  setup { page.current_window.resize_to(390, 844) }

  test "signed-in users can reach Findings on tablets and desktops" do
    stub_github_access
    page.current_window.resize_to(768, 1024)
    sign_in_via_github(users(:one))

    find("button[aria-controls=site-menu]").click
    within("#site-menu") { assert_link I18n.t("navigation.findings"), href: findings_path }

    page.current_window.resize_to(1024, 768)
    within(".site-nav:not(.site-nav--panel)") { click_link I18n.t("navigation.findings") }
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
end
