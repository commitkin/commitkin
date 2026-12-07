require "test_helper"

class PrivacyControllerTest < ActionDispatch::IntegrationTest
  test "signed-out visitors can read the policy and find support on either host" do
    %w[www.commitkin.com app.commitkin.com].each do |host|
      host! host
      get privacy_path

      assert_response :success
      assert_select "h1", "Privacy"
      assert_select "article a[href=?]", "#{Rails.configuration.x.source_url}/issues"
      assert_select "article p", text: /processed more than 14 days ago/
    end
  end
end
