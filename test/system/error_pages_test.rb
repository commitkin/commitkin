require "application_system_test_case"
require "selenium/webdriver/bidi/protocol"

class ErrorPagesSystemTest < ApplicationSystemTestCase
  driven_by :selenium, using: :headless_firefox, options: { name: :firefox_bidi } do |options|
    options.enable_bidi!
  end

  test "a missing page loads the brand and fonts without CSP violations" do
    scripts = Selenium::WebDriver::BiDi::Protocol::Script.new(page.driver.browser)
    preload = scripts.add_preload_script(function_declaration: <<~JS)
      () => {
        window.violations = []
        document.addEventListener("securitypolicyviolation", event => window.violations.push(event.violatedDirective))
      }
    JS
    page.current_window.resize_to(390, 844)
    settings = Rails.application.env_config.merge("action_dispatch.show_detailed_exceptions" => false)
    Rails.application.stub(:env_config, settings) { visit "/missing" }
    assert_selector "main h1", text: I18n.t("errors.show.not_found.title")

    fonts = page.evaluate_script(<<~JS)
      document.fonts.ready.then(() => Array.from(document.fonts)
        .filter(font => font.status === "loaded").map(font => font.family.replaceAll('"', "")))
    JS
    assert_includes fonts, "Instrument Sans"
    assert_includes fonts, "Source Serif 4"
    assert_selector "main svg[role=img] use", count: 2
    assert page.evaluate_script("Array.from(document.querySelectorAll('main use')).every(part => part.getBBox().width > 0)")
    assert page.evaluate_script("document.documentElement.scrollWidth <= window.innerWidth")
    assert_equal [], page.evaluate_script("window.violations")
    click_link I18n.t("errors.show.home")
    assert_current_path root_path
  ensure
    scripts.remove_preload_script(script: preload.script) if preload
  end
end
