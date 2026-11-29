require "test_helper"

class ApplicationSystemTestCase < ActionDispatch::SystemTestCase
  driven_by :selenium, using: :headless_firefox, screen_size: [ 1400, 1400 ]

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

  private

  def sign_in_via_github(user)
    OmniAuth.config.add_mock(:github, uid: user.github_id.to_s,
      info: { nickname: user.login, name: user.name, image: user.avatar_url },
      credentials: { token: user.github_access_token })
    visit login_path
    click_button I18n.t("sessions.new.button")
  end
end
