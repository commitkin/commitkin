require "test_helper"

class WhyControllerTest < ActionDispatch::IntegrationTest
  TITLE = "The test you need might be in another repo"

  setup do
    host! PublicHosts::MARKETING
    https!
  end

  test "the public page links directly to the essay and keeps account actions on the app" do
    get why_path

    assert_response :success
    assert_select "header a[href=?]", "https://app.commitkin.com/session/new", count: 2
    assert_select "article a.btn--primary[href=?]", "https://app.commitkin.com/session/new", I18n.t("why.show.start")
    assert_select "article a.btn--secondary[href=?]", "https://app.commitkin.com/cli#migrate", I18n.t("why.show.try")
    assert_select "footer a[href='/why']", "Why Commitkin?"
    assert_select ".site-nav a[aria-current=page][href='/why']", text: "Why Commitkin?", count: 2
    assert_select "a[href^='/blog']", count: 0
  end

  test "the unsigned, undated essay includes the sources and comparison" do
    get "/why?ref=share"

    assert_response :success
    assert_select "title", "#{TITLE} · Commitkin"
    assert_select "meta[name=description][content*='websocket-driver']"
    assert_select "link[rel=canonical][href=?]", "https://www.commitkin.com/why"
    assert_select "article" do
      assert_select "h1", TITLE
      assert_select "h1 + .essay__body > p:first-child", text: /Twenty-two minutes/
      assert_select "p", text: I18n.t("why.essay.attempts")
      assert_select "time", count: 0
      assert_select "h2", 4
      assert_select "a[href=?]", "#{Rails.configuration.x.docs_url}#try-the-python-click-example"
      assert_select "a[href=?]", "https://app.commitkin.com/cli#release"
      assert_select "a[href=?]", "https://app.commitkin.com/cli#guides"
      assert_select "a[href=?]", "https://github.com/pallets/click", "Click"
      assert_select "p code", "result.stdout"
      assert_select "p code", "result.output"
      assert_select "a[href=?]", "https://github.com/faye/websocket-driver-ruby", "websocket-driver"
      assert_select "a[href=?]", "https://github.com/rails/rails", "Rails"
      assert_select "a[href=?]", "https://github.com/muend/arcgis-mcp-bridge", "arcgis-mcp-bridge"
      assert_select "a[href=?]", "https://github.com/pytest-dev/pytest", "pytest"
      assert_select "a[href=?]", "https://github.com/faye/websocket-driver-ruby/commit/d2152940fae66b9093db93256db7ebff0b70247e"
      assert_select "a[href=?]", "https://github.com/rails/rails/pull/59835"
      assert_select "a[href=?]", "https://github.com/pytest-dev/pytest/issues/15287#issuecomment-6915102048", "reported seven setup errors"
      assert_select "a[href=?]", "https://github.com/pytest-dev/pytest/commit/5e380e409d39bbafb66ad2dcef54ca5b4bdf9ff1"
      assert_select "a[href='/']", count: 0
      assert_select "a[href='/findings/websocket-driver-actioncable']"
      assert_select "a[href='/findings/pytest']"
      assert_select "a[href='/findings']", "more examples"
      assert_select "table caption", text: /arcgis-mcp-bridge/
      assert_select "thead th[scope=col]", 2
      assert_select "tbody th[scope=row]", 4
      assert_select "tbody td" do |cells|
        assert_equal [ "128 passed", "121 passed, 7 setup errors", "121 passed, 7 setup errors", "128 passed" ], cells.map(&:text)
      end
    end
  end

  test "the app links to the marketing host and omits local ports from canonical URLs" do
    host! "app.commitkin.com:1355"
    get new_session_path
    assert_select ".site-nav a[href=?]", "https://www.commitkin.com/why", count: 2
    assert_select "footer a[href=?]", "https://www.commitkin.com/why"
    assert_select "footer a[href=?]", "https://www.commitkin.com/findings", "Findings"

    get why_path
    assert_select "link[rel=canonical][href=?]", "https://www.commitkin.com/why"
    assert_select "article a[href=?]", "https://www.commitkin.com/findings/pytest"
    assert_select "article a[href=?]", "https://www.commitkin.com/", count: 0
  end

  test "old blog links permanently redirect to the essay with the original query string" do
    %w[/blog /blog/how-can-we-stop-breaking-each-others-software].each do |path|
      get "#{path}?ref=share&tag=a%2Fb&tag=c"
      assert_redirected_to "https://www.commitkin.com/why?ref=share&tag=a%2Fb&tag=c", status: :moved_permanently

      head path
      assert_redirected_to "https://www.commitkin.com/why", status: :moved_permanently
    end
  end

  test "the marketing host only exposes the essay and known redirects for reading" do
    head why_path
    assert_response :success
    get "/blog/byline"
    assert_response :not_found
    get "/blog/other/post"
    assert_response :not_found
    post "/blog"
    assert_response :not_found
    post why_path
    assert_response :not_found
  end
end
