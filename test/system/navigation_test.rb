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

  test "signed-in readers can use Blog beside the account controls at desktop width" do
    stub_github_access
    page.current_window.resize_to(960, 800)
    sign_in_via_github(users(:one))

    within(".site-header__desktop .site-nav") do
      click_link "Blog"
    end
    assert_current_path blog_posts_path
    assert_button I18n.t("navigation.sign_out")
    assert_selector ".site-nav a[aria-current=page]", text: "Blog"
    assert page.evaluate_script("document.documentElement.scrollWidth <= window.innerWidth")
    click_link I18n.t("navigation.packages")
    assert_current_path libraries_path
    # Turbo can show the cached Packages page while its request still needs the GitHub stubs.
    assert_selector "html:not([aria-busy]) main h1", text: I18n.t("libraries.index.title")
  end

  test "a visitor can read the essay from the mobile menu and return by keyboard" do
    visit root_path
    find("button[aria-controls=site-menu]").click
    within("#site-menu") { click_link "Blog" }
    assert_current_path blog_posts_path
    find("article h2 a").send_keys(:enter)
    assert_current_path blog_post_path("how-can-we-stop-breaking-each-others-software")
    assert_selector "table th", text: "With the change reverted"
    [ 390, 1280 ].each do |width|
      page.current_window.resize_to(width, 844)
      assert page.evaluate_script("document.documentElement.scrollWidth <= window.innerWidth")
    end
    find_link("All posts").send_keys(:enter)
    assert_current_path blog_posts_path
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
