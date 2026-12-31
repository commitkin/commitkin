require "application_system_test_case"

class NavigationTest < ApplicationSystemTestCase
  PUBLIC_LINKS = [ "Why Commitkin?", "Findings", "MCP", "CLI", "Docs" ]
  SIGNED_IN_LINKS = [ "Packages", "Runs", "Enrollments", "MCP", "CLI", "Docs" ]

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
      assert_link "Why Commitkin?", href: why_path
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
    assert_no_selector ".site-header"
    assert_no_selector "#account-menu"
    assert_button I18n.t("sessions.new.button")
    find(".auth-shell__home").click
    assert_current_path root_path
    assert_header_order [ *PUBLIC_LINKS, "Sign in" ]
  end

  test "overflow menus open and dismiss on Escape and outside clicks" do
    user = users(:one)
    stub_github_access(user)
    stub_github_organization_membership(user, github_installations(:one).account.login)
    page.current_window.resize_to(1280, 800)
    sign_in_via_github(user)

    trigger = find("button[aria-controls=packages-menu]")
    assert_equal "false", trigger["aria-expanded"]
    assert_no_selector "#packages-menu"

    trigger.click
    assert_equal "true", trigger["aria-expanded"]
    assert_selector "#packages-menu a", text: I18n.t("github.manage_access")

    trigger.send_keys(:escape)
    assert_selector "button[aria-controls=packages-menu][aria-expanded=false]:focus"
    assert_no_selector "#packages-menu"

    trigger.click
    find("main h1").click
    assert_equal "false", trigger["aria-expanded"]
    assert_no_selector "#packages-menu"
  end

  test "a visitor can open the essay directly from the mobile menu by keyboard" do
    visit root_path
    find("button[aria-controls=site-menu]").click
    assert_header_order [ *PUBLIC_LINKS, "Sign in" ]
    within("#site-menu") { find_link("Why Commitkin?").send_keys(:enter) }
    assert_current_path why_path
    assert_selector "table th", text: "With the change reverted"
    [ 390, 640, 768, 832, 1280 ].each do |width|
      page.current_window.resize_to(width, 844)
      assert_header_fits
      assert page.evaluate_script("document.documentElement.scrollWidth <= window.innerWidth")
    end
    assert_header_order [ *PUBLIC_LINKS, "Sign in" ]
    find_link("more examples").send_keys(:enter)
    assert_current_path findings_path
    assert_selector ".eyebrow", text: /88 historical replays/i
    within(".findings__languages") do
      assert_link "JavaScript (9)", href: "#language-javascript"
      assert_link "Python (21)", href: "#language-python"
      assert_link "PHP (13)", href: "#language-php"
      assert_link "Rust (9)", href: "#language-rust"
    end
  end

  test "the footer repeats the public menu in order and adds GitHub, Privacy and Terms" do
    visit root_path
    footer = all(".site-footer nav a")
    assert_equal [ *PUBLIC_LINKS, "GitHub", "Privacy", "Terms" ], footer.map(&:text)
    destinations = footer.first(PUBLIC_LINKS.size).map { it[:href] }

    find("button[aria-controls=site-menu]").click
    assert_equal destinations, all("#site-menu nav a").map { it[:href] }
    page.current_window.resize_to(1280, 800)
    assert_equal destinations, all(".site-header__desktop nav a").map { it[:href] }
  end

  test "readers can follow the essay to a local migration or repository setup" do
    visit why_path
    within("article") { click_link I18n.t("why.show.try") }
    assert_current_path %r{/cli#migrate\z}, url: true
    assert_selector "#migrate", text: I18n.t("cli.migrations.heading")

    visit why_path
    within("article") { click_link I18n.t("why.show.start") }
    assert_current_path new_session_path
    assert_button I18n.t("sessions.new.button")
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

  test "skipping the header keeps the active CLI topic through browser history" do
    visit cli_path(anchor: "migrate")
    assert_cli_topic "Migrations"
    page.execute_script("document.querySelector('.skip-link').focus()")
    find(".skip-link:focus").send_keys(:enter)
    assert_selector "main#main:focus"
    assert_current_path %r{/cli#migrate\z}, url: true
    assert_cli_topic "Migrations"
    click_link I18n.t("cli.show.topics.investigate")
    assert_cli_topic "Investigations"

    page.go_back
    assert_current_path %r{/cli#migrate\z}, url: true
    assert_cli_topic "Migrations"
    assert_selector "#migrate"
    assert_no_selector "#investigate"
  end

  test "visitors can jump to the download and return home from the footer" do
    visit root_path
    click_link I18n.t("home.show.download")
    assert_current_path %r{/cli#cli-download\z}, url: true
    assert_selector "#cli-download", text: I18n.t("cli.setup.download.heading")
    assert_cli_topic "Setup"
    find(".site-footer__home").click
    assert_current_path root_path
  end

  test "Migrations is a CLI topic and browser history restores it within CLI" do
    page.current_window.resize_to(1280, 800)
    visit root_path
    within(".site-header__desktop") { click_link "CLI" }
    within(".cli-topics") { click_link "Migrations" }
    assert_current_path %r{/cli#migrate\z}, url: true
    assert_cli_topic "Migrations"

    click_link I18n.t("cli.show.topics.investigate")
    assert_cli_topic "Investigations"
    assert_selector "#investigate"
    assert_no_selector "#migrate"
    page.go_back
    assert_selector "#migrate"
    assert_no_selector "#investigate"
    assert_cli_topic "Migrations"

    within(".site-header__desktop") { click_link "CLI" }
    assert_current_path cli_path
    assert_cli_topic "Setup"
  end

  test "direct CLI links keep the selected heading in view when the other topics collapse" do
    page.current_window.resize_to(1280, 800)
    %w[investigate migrate].each do |anchor|
      visit cli_path(anchor:)
      assert_selector ".cli-topics a[aria-current=location][href='##{anchor}']"
      assert page.evaluate_script(<<~JS), "Expected #{anchor} above the fold"
        document.fonts.ready.then(() => {
          const heading = document.getElementById("#{anchor}").getBoundingClientRect()
          return heading.top >= document.querySelector(".site-header").getBoundingClientRect().bottom &&
            heading.bottom <= window.innerHeight
        })
      JS
    end
  end

  test "release and guide links keep CLI selected in the mobile menu" do
    visit cli_path(anchor: "release")
    find("button[aria-controls=site-menu]").click
    assert_selector "#site-menu a[aria-current=page]", text: "CLI"
    assert_header_order [ *PUBLIC_LINKS, "Sign in" ]
    find("button[aria-controls=site-menu]").click
    click_link I18n.t("cli.migrations.guides.heading")
    assert_selector "#guides:target"
    assert_cli_topic "Migrations"
  end

  private

  def assert_cli_topic(topic)
    assert_selector ".site-nav a[aria-current=page]", text: "CLI", count: 2, visible: :all
    assert_selector ".cli-topics a[aria-current=location]", text: topic
  end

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
