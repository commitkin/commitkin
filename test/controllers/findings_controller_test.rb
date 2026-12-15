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
        assert_select "article > section > pre code", count: 1 do |blocks|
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
        original = css_select("article a[href^='https://github.com/']").reject { it.ancestors("#investigation").any? }
        assert_equal 5, original.size
        assert_equal 2, original.count { it["href"].match?(%r{/(blob|tree)/}) }
        assert_select "#investigation", count: groups["Ruby"].include?(id) ? 1 : 0
      end
    end
  end

  test "public investigations preserve the tested diffs and point to the matching replay" do
    # PR number, App check and SHA-256 of the proposal passed to the CLI.
    replays = {
      "actionview-rspec-rails" => [ 2, 152718819017, "040d058ebc4197cc5a07ca1c7332548f08eba55f5665c16ac518bf401635e09a" ],
      "activerecord-heya" => [ 2, 152717713111, "7c782c44a5712d0df118c26fda08d5d9fa1848ce3e47a2ead73a0ced4941c705" ],
      "concurrent-ruby" => [ 3, 152740484432, "0a2aaae39d2f0461cc6592d5efb0fe912fb67936896be69d5c849566ddf09c7f" ],
      "fluentd" => [ 2, 152718833037, "3865bbfb1ebaa645c41dd95a1a3a8925250a64bdd6f0d9d2b154a1ae51ec540e" ],
      "grape" => [ 2, 152721146496, "3a4690a9488e8b2acf1eda075af81e639efa94911abb2e8e1e468e566129a4e0" ],
      "i18n-discourse" => [ 2, 152717701300, "79fb903bef936383ce06502378cc11758a27bc5cb99a4a6a9bc188195d537d1a" ],
      "json-trino" => [ 2, 152719228844, "3cab8c51810a804c065884675ea3e73ce8637894455e5c5cc8b483e2dd5ca8ff" ],
      "minitest" => [ 2, 152720488557, "cf6ed9b59b4f2cd5311f8cb6dd0a5f83f5cc0f6c9622212c257fedab9b44e01b" ],
      "protocol-http1" => [ 3, 152739966673, "08005112c56959531ca2a74d5e627791314409b693e31493ffc3f6efa7b2e68d" ],
      "puma" => [ 3, 152738274608, "890d428c564f3b0ee3bdf56ce72e12e4197bdf77ed93c71ce052eadd35f16c65" ],
      "puma-excon" => [ 2, 152717618277, "5a7a25c24245fae46c70a89e7603257e86f01b163df631486b007f2d684a8ab8" ],
      "rbs" => [ 2, 152721315991, "794e28537e3ac3feabc0d4ecf0dff4be8f5c9b97e31d17b62903ca575f983f7d" ],
      "rdoc" => [ 2, 152720154604, "69a410dbd4ef9bde2a2431ccd58c0e6e8cb24e7a1f89082d4a21ecfdd71ba2c4" ],
      "ruby-llm" => [ 4, 152708647071, "bbc8d5dada36e60bc4cfeaa9158552a173559c7d017d295f6f8260ec08e9a1dc" ],
      "websocket-driver-actioncable" => [ 2, 152717630310, "a2a0a86c84c1cf32432a1f12d119639ce9f5fcf6cf069b9cfa64b701cdb8ef05" ]
    }

    replays.each do |id, (number, check_id, digest)|
      get finding_path(id)
      assert_response :success
      pr = "https://github.com/commitkin/demo-#{id}/pull/#{number}"
      command = "commitkin investigate --pr #{pr}"
      side = %w[i18n-discourse puma puma-excon rbs].include?(id) ? "producer" : "consumer"
      review = %w[fluentd minitest].include?(id)

      assert_select "section#investigation[aria-labelledby=investigation-title]" do
        assert_select "h2#investigation-title", "Investigation"
        assert_select ".badge", review ? "Review required" : "Verified locally"
        assert_select "strong", text: "Review needed.", count: review ? 1 : 0
        assert_select "a[href=?]", pr
        assert_select "a[href=?]", "#{pr}/checks?check_run_id=#{check_id}"
        assert_select ".cluster a[href*='/blob/']", minimum: 2 do |sources|
          sources.each { assert_match %r{/blob/[0-9a-f]{40}/.+#L\d+}, it["href"] }
        end
        assert_select "details summary", /Proposed patch for .+ \(#{side}\)/
        assert_select "details .meta", /#{review ? "review_required" : "verified_local"}/
        assert_select "details pre.finding__output code", count: 1 do |blocks|
          assert_equal digest, Digest::SHA256.hexdigest(blocks.first.text), id
        end
        assert_select "code[data-clipboard-target=source]", count: 2 do |blocks|
          assert_equal command, blocks.first.text
          assert_includes blocks.last.text, command
          assert_includes blocks.last.text, "GitHub check #{check_id}"
          assert_includes blocks.last.text, "--#{side}-patch"
        end
        assert_select "a[href=?]", "https://app.commitkin.com/cli"
        assert_select "a[href$='#investigate-a-failed-check']"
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
