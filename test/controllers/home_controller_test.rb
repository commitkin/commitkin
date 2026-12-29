require "test_helper"

class HomeControllerTest < ActionDispatch::IntegrationTest
  test "visitors can start setup, download the CLI and compare a pre-merge case with historical replays" do
    get root_path

    assert_response :success
    assert_select "title", "#{I18n.t("home.show.title")} · #{I18n.t("layouts.app_name")}"
    assert_select "meta[name=description][content=?]", I18n.t("home.show.meta_description")
    assert_select "main a[href=?]", new_session_path, text: I18n.t("home.show.connect")
    assert_select "main a[href=?]", cli_path(anchor: "cli-download"), text: I18n.t("home.show.download")
    assert_select ".compatibility-home__overview" do
      assert_select "h1", "Your tests pass. What about theirs?"
      assert_select "a[href=?]", cli_path(anchor: "migrate"), text: I18n.t("home.show.migrate")
      assert_select ".compatibility-home__lead", /existing tests with and without your change/
      assert_select "a.btn--primary[href=?]", new_session_path, text: I18n.t("home.show.setup")
      assert_select ".cobra-feature a[href=?][data-acquisition-event=homepage_example_clicked]", cobra_boa_path
      assert_select ".agent-example", count: 0
      assert_select "a[href=?][data-acquisition-event=homepage_example_clicked]", cobra_boa_path, text: I18n.t("home.show.example")
    end
    assert_select "section[aria-labelledby=local]" do
      assert_select "a[href=?]", cli_path(anchor: "agent-setup"), text: I18n.t("home.show.cli_guide")
      assert_select ".agent-example", count: 0
    end
    assert_select "section[aria-labelledby=mcp]" do
      assert_select "a[href=?]", mcp_guide_path, text: I18n.t("home.show.mcp.connect")
      assert_select "a[href*='/cli']", count: 0
      assert_select "figcaption", "Example conversation"
      assert_select "div:has(.badge--fail) > dt", "Billing"
      assert_select "dd .badge--pass", 2
    end
    assert_select "section[aria-labelledby=trust] p", text: /Commitkin is free and open source/ do
      assert_select "a[href=?]", Rails.configuration.x.source_url, text: "open source"
    end
    assert_select "code", text: /\Acommitkin check\z/
    assert_select "section[aria-labelledby=local] p", text: /JSON by default.*--human/
    assert_select "code", text: /--json/, count: 0
    assert_select "#local", text: I18n.t("home.show.local.heading")
    assert_select "#how-it-works + ol li", 4
    assert_select "#how-it-works + ol li:first-child", text: /reads lockfiles in connected repos/
    assert_select "#enrollment + p", text: /testing a public package if both maintainers approve/
    assert_select "section[aria-labelledby=local] a[href=?]", cli_path(anchor: "install-skills")
    assert_select "section[aria-labelledby=investigate] a[href=?]", finding_path("websocket-driver-actioncable", anchor: "investigation")
    assert_select "section[aria-labelledby=investigate] dl .badge", 4
    assert_select ".compatibility-home__examples" do
      %w[guzzle-psr7 chrono puma].each do |id|
        assert_select "a[href=?]", finding_path(id), text: I18n.t("home.show.outcomes.view_finding")
      end
    end
    assert_select ".replay" do
      assert_select "h2", Comparison::CHECK_NAME
      assert_select ".replay__header .meta", "Historical replay · concurrent-ruby #1062"
      assert_select "code", "logger"
      assert_select "div:has(.badge--fail) > dt", "Active Support 7.0.8.4"
      assert_select "div:has(.badge--pass) > dt", 2 do |apps|
        assert_equal [ "Active Support 7.1.3.4", "i18n 1.14.5" ], apps.map(&:text)
      end
      assert_select "dd .badge--pending", 3
      assert_select "[aria-hidden=true] .badge--pending", 3
      assert_select "a[href=?]", "https://github.com/ruby-concurrency/concurrent-ruby/pull/1062"
    end
    assert_select "footer .site-footer__mark"
  end

  test "each prompt is paired with a separate copyable CLI command" do
    get root_path
    commands = { discover: "commitkin consumers", check: "commitkin check", investigate: "commitkin investigate",
      reproduce: "commitkin investigate --run RUN_UUID --execution EXECUTION_UUID --reproduce" }
    assert_select ".agent-workflow article", 4 do |tasks|
      commands.zip(tasks).each do |(task, command), article|
        assert_select article, "[data-clipboard-target=source]", 2 do |sources|
          assert_equal [ I18n.t("application.agent_prompt.#{task}.text"), command ], sources.map(&:text)
        end
        assert_select article, "button[aria-label=?]", I18n.t("application.agent_prompt.#{task}.copy")
        assert_select article, "button[aria-label=?]", I18n.t("home.show.local.#{task}.copy")
      end
    end
  end

  test "pages enforce a content security policy with a nonce for the import map" do
    get root_path

    policy = response.headers["Content-Security-Policy"]
    assert_includes policy, "default-src 'self'"
    assert_includes policy, "object-src 'none'"
    assert_includes policy, "form-action 'self' https://github.com"
    assert_not_includes policy, "appsignal-endpoint.net"
    assert_select "meta[name=appsignal]", false
    assert_select "script[type=importmap][nonce]"
  end

  test "redirects signed-in users to their packages" do
    sign_in_as users(:one)

    get root_path

    assert_redirected_to libraries_path
  end

  test "www serves marketing with app links in the header, mobile menu, content and footer" do
    host! "www.commitkin.com"
    https!
    get "/"

    assert_response :success
    assert_select ".compatibility-home__lead", I18n.t("home.show.description")
    assert_select "section[aria-labelledby=how-it-works] > p" do |support|
      [ "npm packages", "Python packages", "PHP Composer packages", "Go modules", "Rust crates", "Ruby gems" ].each do |ecosystem|
        assert_includes support.text, ecosystem
      end
    end
    assert_select "meta[property='og:title'][content=?]", "#{I18n.t("home.show.title")} · Commitkin"
    assert_select "meta[property='og:description'][content=?]", I18n.t("home.show.meta_description")
    assert_select "meta[property='og:image'][content=?]", "https://www.commitkin.com/og-card.png"
    assert_select "meta[name='twitter:card'][content=?]", "summary_large_image"
    assert_select "link[rel=canonical][href=?]", "https://www.commitkin.com/"
    assert_select "section[aria-labelledby=release]" do
      assert_select "a[href=?]", "https://app.commitkin.com/cli#release"
      assert_select "a[href=?]", "https://app.commitkin.com/cli#guides"
      assert_select "a[href=?]", "#{Rails.configuration.x.docs_url}#try-the-ruby-rack-example"
      assert_select "tbody tr" do |rows|
        assert_equal [ %w[200 A123], %w[200 Missing], %w[200 A123] ], rows.map { it.css("td").map { |cell| cell.text.strip } }
      end
    end
    assert_select "section[aria-labelledby=outcomes] code", text: "quarter()"
    { npm: "configure-an-npm-consumer", python: "configure-a-python-consumer", php: "configure-a-php-consumer",
      go: "configure-a-go-consumer", rust: "configure-a-rust-consumer", rubygems: "configure-a-ruby-consumer" }.each do |ecosystem, anchor|
      assert_select "section[aria-labelledby=how-it-works] a[href=?]", "#{Rails.configuration.x.docs_url}##{anchor}",
        text: I18n.t("package_ecosystems.#{ecosystem}")
    end
    assert_select "header .site-header__logo[href='/']"
    [ "header .site-header__desktop", "#site-menu" ].each do |section|
      assert_select "#{section} a[href=?]", "https://app.commitkin.com/session/new"
      assert_select "#{section} a[href=?]", mcp_guide_path, text: "MCP"
      assert_select "#{section} a[href=?]", "https://app.commitkin.com/cli", text: "CLI"
    end
    assert_select "nav a[href=?]", "https://app.commitkin.com/cli#migrate", count: 0
    assert_select "main a[href=?]", "https://app.commitkin.com/cli#cli-download", text: I18n.t("home.show.download")
    assert_select "main a[href=?]", "https://app.commitkin.com/cli#migrate"
    assert_select "main header p", text: /Free and open source/
    assert_select "main a[href=?]", "https://app.commitkin.com/cli#install-skills", text: I18n.t("shared.install_agent_skill")
    assert_select "main header a.btn--primary[href=?]", "https://app.commitkin.com/session/new", text: I18n.t("home.show.setup")
    assert_select "main a[href=?]", "https://app.commitkin.com/cli#agent-setup", text: I18n.t("home.show.cli_guide")
    assert_select "section[aria-labelledby=local] a[href=?]", "https://app.commitkin.com/cli#investigate", text: I18n.t("home.show.local.guide")
    assert_select "main a[href=?]", "/privacy"
    assert_select "footer a[href='/'][aria-label=?]", I18n.t("layouts.home")
    assert_select "footer a[href=?]", "/privacy"
    assert_select "footer a[href=?]", "#{Rails.configuration.x.source_url}/issues", count: 0
    assert_select "footer a[href=?]", Rails.configuration.x.docs_url
    assert_select "footer a[href=?]", "https://app.commitkin.com/cli"
    assert_select "footer a[href=?]", Rails.configuration.x.source_url, text: "GitHub", count: 1
    assert_select "a[href='/session/new'], a[href='/cli']", count: 0
    get "/icon.svg"
    assert_response :success
  end

  test "the apex permanently redirects paths and query strings to HTTPS www or app" do
    host! "commitkin.com"
    [ "/?ref=github", "/news/launch?tag=a%2Fb&tag=c", "/icon.svg" ].each do |path|
      get path
      assert_redirected_to "https://www.commitkin.com#{path}", status: :moved_permanently
    end
    [ "/cli", "/install.sh", "/session/new" ].each do |path|
      get path
      assert_redirected_to "https://app.commitkin.com#{path}", status: :moved_permanently
    end
  end

  test "app routes and GitHub endpoints are unavailable on the marketing host with branded 404 HTML" do
    host! "WWW.COMMITKIN.COM"
    get "/cli"
    assert_response :not_found
    assert_select "h1", I18n.t("errors.show.not_found.title")
    get "/auth/github/callback"
    assert_response :not_found
    post "/webhooks/github"
    assert_response :not_found
    get "/.well-known/security.txt"
    assert_response :success
  end

  test "the app root opens sign-in or the user's packages" do
    host! "app.commitkin.com"
    https!
    get "/"
    assert_redirected_to new_session_url
    follow_redirect!
    assert_select "a[href=?]", "https://www.commitkin.com/"

    sign_in_as users(:one)
    get "/"
    assert_redirected_to libraries_url
  end
end
