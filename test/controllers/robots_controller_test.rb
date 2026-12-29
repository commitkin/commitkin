require "test_helper"

class RobotsControllerTest < ActionDispatch::IntegrationTest
  test "marketing host advertises the sitemap" do
    host! PublicHosts::MARKETING
    get "/robots.txt"

    assert_response :success
    assert_equal "text/plain", response.media_type
    assert_includes response.body, "Sitemap: https://www.commitkin.com/sitemap.xml"
  end

  test "app host allows /cli and disallows private app and auth routes" do
    host! PublicHosts::APP
    get "/robots.txt"

    assert_response :success
    assert_includes response.body, "Allow: /cli"
    assert_includes response.body, "Disallow: /session"
    assert_includes response.body, "Disallow: /oauth/"
    assert_includes response.body, "Disallow: /api/"
    assert_includes response.body, "Disallow: /erasures"
  end
end
