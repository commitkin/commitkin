require "test_helper"

class TermsControllerTest < ActionDispatch::IntegrationTest
  test "signed-out visitors can read the hosted service terms" do
    host! PublicHosts::MARKETING
    get terms_path

    assert_response :success
    assert_select "h1", "Terms"
    assert_select "article p", text: /MIT License/
    assert_select "article a[href='mailto:hello@justinko.dev']", text: "hello@justinko.dev"
    assert_select "article a[href=?]", privacy_path
  end
end
