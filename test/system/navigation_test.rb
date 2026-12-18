require "application_system_test_case"

class NavigationTest < ApplicationSystemTestCase
  PUBLIC_LINKS = [ "Why?", "Findings", "Agents & CLI", "Docs" ]
  SIGNED_IN_LINKS = [ "Packages", "Runs", "Enrollments", *PUBLIC_LINKS, "Account settings", "Sign out" ]

  # System tests share one browser session, so set the phone viewport for each test.
  setup { page.current_window.resize_to(390, 844) }

  test "signed-in users can reach Findings on tablets and desktops" do
    user = users(:one)
    stub_github_access(user)
    # Resizing can put Account settings under the pointer and trigger a Turbo prefetch.
    stub_github_organization_membership(user, github_installations(:one).account.login)
    page.current_window.resize_to(768, 1024)
    sign_in_via_github(user)

    find("button[aria-controls=site-menu]").click
    within("#site-menu") { assert_link I18n.t("navigation.findings"), href: findings_path }
    assert_header_order SIGNED_IN_LINKS

    page.current_window.resize_to(1024, 768)
    within(".site-nav:not(.site-nav--panel)") { click_link I18n.t("navigation.findings") }
    assert_current_path findings_path
    assert_header_fits
  end

  test "signed-in readers can reach the essay beside the account controls at desktop width" do
    stub_github_access
    page.current_window.resize_to(960, 800)
    sign_in_via_github(users(:one))

    within(".site-header__desktop .site-nav") do
      click_link "Why?"
    end
    assert_current_path why_path
    assert_button I18n.t("navigation.sign_out")
    assert_header_order SIGNED_IN_LINKS
    assert_selector ".site-nav a[aria-current=page]", text: "Why?"
    assert_header_fits
    click_link I18n.t("navigation.packages")
    assert_current_path libraries_path
    # Turbo can show the cached Packages page while its request still needs the GitHub stubs.
    assert_selector "html:not([aria-busy]) main h1", text: I18n.t("libraries.index.title")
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
    assert_equal expected, controls.map(&:text)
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
