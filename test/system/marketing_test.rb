require "application_system_test_case"

class MarketingTest < ApplicationSystemTestCase
  # System tests share one browser session, so set the phone viewport for each test.
  setup { page.current_window.resize_to(390, 844) }

  test "a mobile visitor can download the CLI and find token setup" do
    digest = "a" * 64
    RunnerRelease.stub(:digests, { "linux-amd64" => digest }) do
      visit root_path
      assert_selector "code", text: "commitkin check --json"
      assert page.evaluate_script("document.documentElement.scrollWidth <= window.innerWidth")
      click_link "Download the CLI"
      assert_current_path runner_downloads_path
      assert_link "linux-amd64", href: runner_binary_path(digest: digest, platform: "linux-amd64")
      assert_text "COMMITKIN_TOKEN"
      assert page.evaluate_script("document.documentElement.scrollWidth <= window.innerWidth")
      click_link "Coverage"
      assert_current_path login_path
      assert_button "Sign in with GitHub"
    end
  end
end
