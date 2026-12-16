require "test_helper"

class PostDeployTest < ActiveSupport::TestCase
  APP = "https://app.commitkin.com"
  SITE = "https://www.commitkin.com"
  STYLESHEET = "/assets/fonts-1234abcd.css"
  HOOK = Rails.root.join(".kamal/hooks/post-deploy")

  setup do
    @fonts = Rails.root.glob("app/assets/fonts/*.woff2").to_h do |file|
      [ "/assets/#{file.basename(".woff2")}-abcd1234.woff2", file.binread ]
    end
    stylesheet = %(<link rel="stylesheet" href="#{STYLESHEET}">)
    form = '<form method="post" action="/auth/github"></form>'
    stub_request(:get, "#{APP}/up")
    stub_request(:get, "#{APP}/session/new").to_return(body: stylesheet + form)
    stub_request(:get, "#{SITE}/").to_return(body: stylesheet)

    css = @fonts.keys.map { |path| %(@font-face { src: url("#{path}") format('woff2'); }) }.join("\n")
    [ APP, SITE ].each do |host|
      stub_request(:get, host + STYLESHEET).to_return(body: css)
      @fonts.each { |path, bytes| stub_request(:get, host + path).to_return(body: bytes) }
    end
  end

  test "rejects an unhealthy app" do
    stub_request(:get, "#{APP}/up").to_return(status: 503)
    assert_check_fails "/up returned 503"
  end

  test "checks health, GitHub sign-in and each compiled font on both hosts" do
    capture_io { load HOOK, true }

    assert_requested :get, "#{APP}/up"
    @fonts.each_key do |path|
      assert_requested :get, APP + path
      assert_requested :get, SITE + path
    end
  end

  test "still rejects a missing sign-in form" do
    stub_request(:get, "#{APP}/session/new").to_return(body: "<html></html>")
    assert_check_fails "GitHub sign-in form missing"
  end

  test "rejects a missing stylesheet link on the marketing site" do
    stub_request(:get, "#{SITE}/").to_return(body: "<html></html>")
    assert_check_fails "www.commitkin.com missing font stylesheet"
  end

  test "rejects an off-site stylesheet even with a matching fingerprinted path" do
    link = %(<link rel="stylesheet" href="https://example.org#{STYLESHEET}">)
    stub_request(:get, "#{SITE}/").to_return(body: link)
    assert_check_fails "www.commitkin.com missing font stylesheet"
  end

  test "rejects a missing stylesheet response" do
    stub_request(:get, APP + STYLESHEET).to_return(status: 404)
    assert_check_fails "#{STYLESHEET} returned 404"
  end

  test "rejects an incomplete stylesheet" do
    stub_request(:get, SITE + STYLESHEET).to_return(body: "body {}")
    assert_check_fails "in #{STYLESHEET}"
  end

  test "rejects a missing font on the app host" do
    path = @fonts.keys.last
    stub_request(:get, APP + path).to_return(status: 404)
    assert_check_fails "app.commitkin.com#{path} returned 404"
  end

  test "rejects a truncated font even with a WOFF2 signature and HTTP 200" do
    path = @fonts.keys.last
    stub_request(:get, SITE + path).to_return(body: "wOF2")
    assert_check_fails "www.commitkin.com#{path} is not the expected font"
  end

  private

  def assert_check_fails(message)
    _, error = capture_io do
      failure = assert_raises(SystemExit) { load HOOK, true }
      refute_predicate failure, :success?
    end
    assert_includes error, message
  end
end
