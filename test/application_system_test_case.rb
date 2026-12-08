require "test_helper"
require_relative "test_helpers/github_sign_in_test_helper"

class ApplicationSystemTestCase < ActionDispatch::SystemTestCase
  include GitHubSignInTestHelper

  driven_by :selenium, using: :headless_firefox, screen_size: [ 1400, 1400 ]

  setup do
    @forgery_protection = ActionController::Base.allow_forgery_protection
    ActionController::Base.allow_forgery_protection = true
  end

  teardown do
    ActionController::Base.allow_forgery_protection = @forgery_protection
  end

  private

  def sign_in_via_github(user)
    with_github_sign_in(user) do
      visit libraries_path
      assert_current_path new_session_path
      click_button I18n.t("sessions.new.button")
      assert_current_path libraries_path
    end
  end
end
