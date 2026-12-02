require "test_helper"

class DeveloperSignInTest < ActionView::TestCase
  test "the developer callback form starts with the seeded login" do
    render template: "sessions/developer"

    assert_select "form[action='/auth/developer/callback'][method='get']" do
      assert_select "input[name=login][value=demo]"
    end
  end
end
