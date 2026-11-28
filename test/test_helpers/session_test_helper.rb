module SessionTestHelper
  def self.included(base)
    base.setup do
      OmniAuth.config.test_mode = true
    end

    base.teardown do
      OmniAuth.config.mock_auth[:github] = nil
    end
  end

  def sign_in_as(user)
    Current.session = user.sessions.create!

    ActionDispatch::TestRequest.create.cookie_jar.tap do |cookie_jar|
      cookie_jar.signed[authentication_cookie_name] = Current.session.id
      cookies[authentication_cookie_name] = cookie_jar[authentication_cookie_name]
    end
  end

  def sign_out
    Current.session&.destroy!
    cookies.delete(authentication_cookie_name)
  end

  def authentication_cookie_name
    Rails.application.config.x.authentication_cookie_name.to_s
  end
end

ActiveSupport.on_load(:action_dispatch_integration_test) do
  include SessionTestHelper
end
