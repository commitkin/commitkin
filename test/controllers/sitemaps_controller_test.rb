require "test_helper"

class SitemapsControllerTest < ActionDispatch::IntegrationTest
  test "serves an XML sitemap of public marketing pages, findings and CLI guide" do
    host! PublicHosts::MARKETING
    get "/sitemap.xml"

    assert_response :success
    assert_equal "application/xml", response.media_type
    assert_includes response.body, "<loc>https://www.commitkin.com/</loc>"
    assert_includes response.body, "<loc>https://www.commitkin.com/why</loc>"
    assert_includes response.body, "<loc>https://www.commitkin.com/findings</loc>"
    assert_includes response.body, "<loc>https://www.commitkin.com/findings/cobra-boa</loc>"
    assert_includes response.body, "<loc>https://www.commitkin.com/findings/pandas-xarray</loc>"
    assert_includes response.body, "<loc>https://www.commitkin.com/findings/twig-symfony</loc>"
    assert_includes response.body, "<loc>https://www.commitkin.com/mcp-server</loc>"
    assert_includes response.body, "<loc>https://www.commitkin.com/privacy</loc>"
    assert_includes response.body, "<loc>https://www.commitkin.com/terms</loc>"
    assert_includes response.body, "<loc>https://app.commitkin.com/cli</loc>"
  end
end
