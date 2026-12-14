require "test_helper"

class FindingsControllerTest < ActionDispatch::IntegrationTest
  setup do
    host! PublicHosts::MARKETING
    https!
  end

  test "marketing visitors can read every replay and follow its public evidence" do
    get root_path
    assert_select ".compatibility-home__overview a[href=?]", findings_path

    get findings_path
    assert_response :success
    assert_select ".site-nav a[aria-current=page][href=?]", findings_path, text: "Findings", count: 2
    assert_select "main h1", "Downstream findings"
    assert_select "main li a", 58
    groups = {
      "JavaScript" => %w[pierre-highlights dayjs jsdom lezer-lr react-hook-form typescript-eslint],
      "Python" => %w[click-kedro cython docutils packaging packaging-markers pandas-index pydantic-expression pytest pytest-xdist-nodeid pytest-fixture-registry],
      "PHP" => %w[commonmark composer doctrine-orm guzzle-psr7 laravel-framework monolog php-parser phpstan-infinite phpunit symfony twig],
      "Go" => %w[chalkos chi client-golang confighttp google-cloudtasks inference-gateway-sdk parse pflag pgx quic-go],
      "Rust" => %w[rust-bindgen chrono flate2 rust-libc rust-object aws-smithy-types],
      "Ruby" => %w[actionview-rspec-rails activerecord-heya concurrent-ruby fluentd grape i18n-discourse json-trino minitest protocol-http1 puma puma-excon rbs rdoc ruby-llm websocket-driver-actioncable]
    }
    assert_select "main nav[aria-label=?] a", I18n.t("findings.index.languages") do |links|
      assert_equal groups.map { |language, ids| "#{language} (#{ids.size})" }, links.map(&:text)
      assert_equal groups.keys.map { "#language-#{it.downcase}" }, links.map { it["href"] }
    end
    assert_select "main section" do |sections|
      assert_equal groups.keys, sections.map { it.at_css("h2").text }
      assert_equal groups.keys.map { "language-#{it.downcase}" }, sections.map { it.at_css("h2")["id"] }
      assert_equal groups.values, sections.map { it.css("li").map { |item| item["id"] } }
    end
    groups.values.flatten.each do |id|
      assert_select "main li##{id} a[href=?]", finding_path(id)
    end

    groups.values.flatten.each do |id|
      get finding_path(id)
      assert_response :success
      assert_select ".site-nav a[aria-current=page][href=?]", findings_path, count: 2
      assert_select "article a[href=?]", findings_path
      assert_select "article" do
        finding = I18n.t("findings.cases").find { it[:id] == id }
        assert_select "h1", finding[:headline]
        assert_select ".finding__comparison .badge" do |badges|
          assert_equal %w[Passed Failed Failed Passed], badges.map(&:text)
        end
        finding[:observations].each_value do |observation|
          assert_select ".finding__comparison dd span", observation
        end
        assert_select "pre code", count: 1 do |blocks|
          assert_equal finding[:excerpt], blocks.first.text
        end
        assert_select "a[href=?]", "https://app.commitkin.com/session/new", text: "Check your own package"
        related = case id
        when "packaging" then %w[packaging-markers click-kedro]
        when "packaging-markers" then %w[packaging click-kedro]
        when "pytest" then %w[pytest-xdist-nodeid pytest-fixture-registry]
        when "pytest-xdist-nodeid" then %w[pytest pytest-fixture-registry]
        when "pytest-fixture-registry" then %w[pytest pytest-xdist-nodeid]
        when "puma" then %w[puma-excon actionview-rspec-rails]
        when "puma-excon" then %w[puma actionview-rspec-rails]
        else groups.values.find { it.include?(id) } - [ id ]
        end
        links = css_select("article a[href^='/findings/']")
        assert_equal related.first(2).map { finding_path(it) }, links.map { it["href"] }
        finding[:links].each_value { |url| assert_select "a[href=?]", url }
        demo = "https://github.com/commitkin/demo-#{id}/pull/1"
        assert_select "a[href=?]", demo
        assert_select "a[href^=?]", "#{demo}/checks?check_run_id="
        assert_select "a[href*='/blob/'], a[href*='/tree/']", 2
        assert_select "a[href^='https://github.com/']", 5
      end
    end
  end

  test "unknown findings are not public pages" do
    get finding_path("unknown")
    assert_response :not_found
    get "/findings/puma/extra"
    assert_response :not_found
  end
end
