require "test_helper"

class BlogPostsControllerTest < ActionDispatch::IntegrationTest
  SLUG = "how-can-we-stop-breaking-each-others-software"
  TITLE = "How can we stop breaking each other’s software?"

  setup do
    host! PublicHosts::MARKETING
    https!
  end

  test "the public index links to the dated essay and keeps account actions on the app" do
    get "/blog"

    assert_response :success
    assert_select "title", "Blog · Commitkin"
    assert_select "meta[name=description][content*='open source']"
    assert_select "link[rel=canonical][href=?]", "https://www.commitkin.com/blog"
    assert_select "main h1", "Blog"
    assert_select "article:has(a[href=?])", "/blog/#{SLUG}" do
      assert_select "time[datetime='2026-12-17']", "December 17, 2026"
      assert_select "h2 a", text: /#{Regexp.escape(TITLE)}/
      assert_select "p", text: /Rails’ nightly CI broke/
    end
    assert_select "header a[href=?]", "https://app.commitkin.com/session/new", count: 2
    assert_select "footer a[href='/blog']", "Blog"
    assert_select ".site-nav a[aria-current=page][href='/blog']", count: 2
  end

  test "the public essay includes the sources, comparison and return link" do
    get "/blog/#{SLUG}?ref=share"

    assert_response :success
    assert_select "title", "#{TITLE} · Commitkin"
    assert_select "meta[name=description][content*='websocket-driver']"
    assert_select "link[rel=canonical][href=?]", "https://www.commitkin.com/blog/#{SLUG}"
    assert_select ".site-nav a[aria-current=page][href='/blog']", count: 2
    assert_select "article" do
      assert_select "a[href='/blog']", "All posts"
      assert_select "h1", TITLE
      assert_select "header p", text: /December 17, 2026.*Justin Ko/
      assert_select "h2", 3
      assert_select "a[href=?]", "https://github.com/rails/rails/pull/59835"
      assert_select "a[href=?]", "https://github.com/pytest-dev/pytest/issues/15287#issuecomment-6915102048"
      assert_select "a[href='/']", "Commitkin"
      assert_select "a[href='/findings/websocket-driver-actioncable']"
      assert_select "a[href='/findings/pytest']"
      assert_select "a[href='/findings']", "58 examples"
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
    assert_select ".site-nav a[href=?]", "https://www.commitkin.com/blog", count: 2
    assert_select "footer a[href=?]", "https://www.commitkin.com/blog"

    get blog_post_path(SLUG)
    assert_select "link[rel=canonical][href=?]", "https://www.commitkin.com/blog/#{SLUG}"
    assert_select "article a[href=?]", "https://www.commitkin.com/findings/pytest"
    assert_select "article a[href=?]", "https://www.commitkin.com/"
  end

  test "only published posts are available on the marketing host" do
    head blog_post_path(SLUG)
    assert_response :success
    get "/blog/byline"
    assert_response :not_found
    get "/blog/other/post"
    assert_response :not_found
    post "/blog"
    assert_response :not_found
  end
end
