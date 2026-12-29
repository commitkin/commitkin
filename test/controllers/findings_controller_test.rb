require "test_helper"

class FindingsControllerTest < ActionDispatch::IntegrationTest
  COMPARISON_ONLY = {
    "agentfox-workspace-api" => 156820056180,
    "anthropic-pydantic-ai" => 157166970020,
    "banbot" => 156419636678,
    "click-typer" => 158131388099,
    "datadog-api-client-go" => 156457423600,
    "flow-vault" => 156450200418,
    "go-fabric" => 156819759625,
    "go-fs" => 156653398989,
    "go-gh" => 156419737035,
    "go-unifi" => 156419857267,
    "interpolate" => 157031644314,
    "kubernetes-airflow" => 157168019536,
    "nsgo" => 156476469399,
    "opentelemetry-api-fastapi" => 157106186230,
    "phpdotenv" => 157039116899,
    "rust-url-deno" => 157247936923,
    "starlette" => 157107252320,
    "transformers" => 157117658709,
    "umath" => 157032827321
  }.freeze

  setup do
    host! PublicHosts::MARKETING
    https!
  end

  test "the pre-merge case links the local comparison to the original PR and the author's fix" do
    get findings_path
    assert_select ".cobra-feature a[href=?][data-acquisition-event=findings_index_detail_clicked]", cobra_boa_path
    assert_select ".findings__index a[href=?]", cobra_boa_path, count: 0

    get "/findings/cobra-boa"
    assert_response :success
    permalink = "https://www.commitkin.com/findings/cobra-boa"
    title = "How Commitkin caught a Cobra regression before merge"
    assert_select "title", "#{title} · Commitkin"
    assert_select "link[rel=canonical][href=?]", permalink
    assert_select "meta[property='og:url'][content=?]", permalink
    assert_select "meta[property='og:title'][content=?]", "#{title} · Commitkin"
    assert_select "meta[property='og:description'][content=?]", I18n.t("findings.cobra_boa.description")
    assert_select ".site-nav a[aria-current=page][href=?]", findings_path, count: 2
    assert_select "article" do
      assert_select "h1", title
      assert_select ".cobra-results .badge" do |badges|
        assert_equal [ "829 passed", "822 passed · 7 failed", "829 passed" ], badges.map(&:text)
      end
      assert_select "pre code", /middle leaf --db after\s+params.DB = "", want "after"/
      assert_select "code", "c.mergePersistentFlags()"
      assert_select "code", "TestPersistentFlagChangedVisibleOnDeclaringCommand"
      assert_select "a[href=?]", "https://github.com/GiGurra/boa/blob/4271de766d63b9ecdbc594368b8e22fcda7ab0a0/pkg/boa/persistent_test.go#L15-L56"
      %w[issues/2251 pull/2263 pull/2263#issuecomment-8093776189 pull/2263#issuecomment-8094660410
         commit/7e347144575b042e329f09a3d14110197f6d293a commit/004b00810e4a9f8c6d9e0a9cffa2bfadde548f89
         commit/7d4ca71f9419576ef02285324bd332b8cbccf162].each do |path|
        assert_select "a[href=?]", "https://github.com/spf13/cobra/#{path}"
      end
      assert_select "a[href=?][data-acquisition-event=finding_connect_clicked]", "https://app.commitkin.com/session/new"
      assert_select "a[href=?]", "https://app.commitkin.com/cli", text: I18n.t("findings.cobra_boa.try_cli")
      assert_select "dl.summary-list > div", count: 4
      assert_select "#investigation, [data-acquisition-event=finding_check_clicked]", count: 0
    end

    get "/findings/cobra-boa.patch"
    assert_response :not_found
  end

  test "marketing visitors can read every replay and follow its public evidence" do
    get root_path
    assert_select "section[aria-labelledby=investigate] a[href=?]", findings_path

    get findings_path
    assert_response :success
    assert_select ".site-nav a[aria-current=page][href=?]", findings_path, text: "Findings", count: 2
    assert_select "main h1", "What broke after a dependency changed?"
    assert_select "main header a[href=?]", finding_path("click-typer")
    assert_select "main header a[href=?]", mcp_guide_path(anchor: "public")
    assert_select "main header details p", text: I18n.t("findings.index.controls")
    assert_select "main .eyebrow", "88 historical replays"
    assert_select "aside[aria-labelledby=migrations] a[href=?]", "https://app.commitkin.com/cli#migrate"
    groups = {
      "JavaScript" => %w[pierre-highlights dayjs jsdom jsdom-socialreins lezer-lr react-hook-form typescript-eslint undici vitest-stryker],
      "Python" => %w[anthropic-pydantic-ai click-kedro click-typer cython docutils kubernetes-airflow numpy-sklearn openai-agents opentelemetry-api-fastapi packaging packaging-markers pandas-index pandas-xarray pillow-skimage pydantic-expression pytest pytest-xdist-nodeid pytest-fixture-registry pytest-cheme starlette transformers],
      "PHP" => %w[commonmark composer doctrine-orm guzzle-psr7 laravel-framework monolog php-parser phpdotenv phpstan-infinite phpunit symfony twig twig-symfony],
      "Go" => %w[banbot chalkos chi client-golang confighttp datadog-api-client-go flow-vault agentfox-workspace-api go-fabric go-fs go-gh go-unifi google-cloudtasks inference-gateway-sdk interpolate nsgo parse pflag pgx quic-go],
      "Rust" => %w[rust-bindgen chrono flate2 hickory-server-iroh rust-libc rust-object serde-json-cardano aws-smithy-types rust-url-deno],
      "Ruby" => %w[actionview-rspec-rails activerecord-heya concurrent-ruby fluentd grape i18n-discourse json-trino minitest protocol-http1 puma puma-excon rbs rdoc ruby-llm umath websocket-driver-actioncable]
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
      investigation_count = COMPARISON_ONLY.key?(id) ? 0 : 1
      assert_select "main li##{id} a[href=?]", finding_path(id, anchor: "investigation"), count: investigation_count
      assert_select "main li##{id} .badge", count: investigation_count
    end

    assert_select "#websocket-driver-actioncable .badge--pass", "Verified locally"
    assert_select "#undici .badge--pass", "Verified locally"
    assert_select "#vitest-stryker .badge--pass", "Verified locally"
    assert_select "#hickory-server-iroh .badge--pass", "Verified locally"
    assert_select "#jsdom-socialreins .badge--pass", "Verified locally"
    assert_select "#serde-json-cardano .badge--pass", "Verified locally"
    assert_select "#numpy-sklearn .badge--pass", "Verified locally"
    assert_select "#openai-agents .badge--pass", "Verified locally"
    assert_select "#pandas-xarray .badge--pass", "Verified locally"
    assert_select "#pillow-skimage .badge--pass", "Verified locally"
    assert_select "#twig-symfony .badge--pass", "Verified locally"
    assert_select "#pytest-cheme .badge--caution", "Review required"
    assert_select "#minitest .badge--caution", "Review required"
    assert_select "#pytest-xdist-nodeid .badge--caution", "Installed package changed"
    assert_select "#rust-object .badge--caution", "Dependency changed"
    assert_select ".badge--pass", text: "Verified locally · compile only"

    groups.values.flatten.each do |id|
      get finding_path(id)
      assert_response :success
      assert_select ".site-nav a[aria-current=page][href=?]", findings_path, count: 2
      assert_select "article a[href=?]", findings_path
      assert_select "a[href^=?]", "#{Rails.configuration.x.source_url}/releases/", count: 0
      assert_select "article" do
        finding = I18n.t("findings.cases").find { it[:id] == id }
        assert_select "h1", finding[:headline]
        assert_select ".finding__comparison .badge" do |badges|
          expected = finding[:observations][:retry].present? ? %w[Passed Failed Failed Passed] : %w[Passed Failed Passed]
          assert_equal expected, badges.map(&:text), id
        end
        finding[:observations].each_value do |observation|
          assert_select ".finding__comparison dd span", observation
        end
        assert_select "article > section > pre code", count: 1 do |blocks|
          assert_equal finding[:excerpt], blocks.first.text
        end
        assert_select "a[href=?]", "https://app.commitkin.com/session/new", text: "Check your own package"
        related = case id
        when "click-kedro" then %w[click-typer anthropic-pydantic-ai]
        when "click-typer" then %w[click-kedro anthropic-pydantic-ai]
        when "jsdom" then %w[jsdom-socialreins pierre-highlights]
        when "jsdom-socialreins" then %w[jsdom pierre-highlights]
        when "packaging" then %w[packaging-markers anthropic-pydantic-ai]
        when "packaging-markers" then %w[packaging anthropic-pydantic-ai]
        when "pandas-index" then %w[pandas-xarray anthropic-pydantic-ai]
        when "pandas-xarray" then %w[pandas-index anthropic-pydantic-ai]
        when "twig" then %w[twig-symfony commonmark]
        when "twig-symfony" then %w[twig commonmark]
        when "pytest" then %w[pytest-xdist-nodeid pytest-fixture-registry]
        when "pytest-xdist-nodeid" then %w[pytest pytest-fixture-registry]
        when "pytest-fixture-registry", "pytest-cheme" then %w[pytest pytest-xdist-nodeid]
        when "puma" then %w[puma-excon actionview-rspec-rails]
        when "puma-excon" then %w[puma actionview-rspec-rails]
        else groups.values.find { it.include?(id) } - [ id ]
        end
        links = css_select("article a[href^='/findings/']")
        assert_equal related.first(2).map { finding_path(it) }, links.map { it["href"] }
        finding[:links].each_value { |url| assert_select "a[href=?]", url }
        demo = case id
        when "agentfox-workspace-api" then "https://github.com/commitkin/demo-agentkit-go/pull/1"
        when "anthropic-pydantic-ai" then "https://github.com/commitkin/demo-anthropic-sdk-python/pull/1"
        when "go-fs" then "https://github.com/commitkin/demo-go-fs-multipart/pull/1"
        when "hickory-server-iroh" then "https://github.com/commitkin/demo-hickory-server/pull/1"
        when "jsdom-socialreins" then "https://github.com/commitkin/demo-jsdom-matchmedia/pull/1"
        when "kubernetes-airflow" then "https://github.com/commitkin/demo-kubernetes-python/pull/1"
        when "numpy-sklearn" then "https://github.com/commitkin/demo-numpy/pull/1"
        when "openai-agents" then "https://github.com/commitkin/demo-openai-python/pull/1"
        when "opentelemetry-api-fastapi" then "https://github.com/commitkin/demo-opentelemetry-api/pull/1"
        when "pandas-xarray" then "https://github.com/commitkin/demo-pandas-structured-index/pull/1"
        when "pillow-skimage" then "https://github.com/commitkin/demo-pillow/pull/1"
        when "pytest-cheme" then "https://github.com/commitkin/demo-pytest-approx-nesting/pull/1"
        when "rust-url-deno" then "https://github.com/commitkin/demo-rust-url/pull/1"
        when "serde-json-cardano" then "https://github.com/commitkin/demo-serde-json/pull/1"
        when "twig-symfony" then "https://github.com/commitkin/demo-twig-unwrap/pull/1"
        when "undici" then "https://github.com/commitkin/demo-undici/pull/22"
        when "vitest-stryker" then "https://github.com/commitkin/demo-vitest/pull/1"
        else "https://github.com/commitkin/demo-#{id}/pull/1"
        end
        assert_select "a[href=?]", demo
        assert_select "a[href^=?]", "#{demo}/checks?check_run_id="
        original = css_select("article a[href^='https://github.com/']").reject { it.ancestors("#investigation").any? }
        assert_equal 5, original.size
        assert_equal 2, original.count { it["href"].match?(%r{/(blob|tree)/}) }
        if (check_id = COMPARISON_ONLY[id])
          assert_select "a[href=?]", "#{demo}/checks?check_run_id=#{check_id}"
          assert_select "#investigation", count: 0
        else
          assert_select "#investigation", count: 1
        end
        assert_select ".finding__comparison dt", text: "Repeat run", count: finding[:observations][:retry].present? ? 1 : 0
      end
    end
  end

  test "public investigations preserve the tested diffs and point to the matching replay" do
    # PR number, App check and SHA-256 of the proposal tested locally.
    replays = {
      "pierre-highlights" => [ 2, 153395030195, "06c0bc3bccb09859f4cb6a6edf8c3e15cfdd9a04a57b78899e8fe9b26df1399c" ],
      "dayjs" => [ 2, 153394319779, "e746f09f3c4c5cf6641813c07fc17bc05c94faf72a870c086b6a1db5ae0e8562" ],
      "jsdom" => [ 2, 153393038941, "42e6b3a6ff55e9f26d6ed237438dc121e5bc53e8f6727f546b9eb52c32720014" ],
      "jsdom-socialreins" => [ 1, 160220807940, "fc50e57e071011416c1af1bdf7425e63fc7a67a650e5c713a8abfb65ca06c847" ],
      "lezer-lr" => [ 2, 153392963413, "02f95926923a3f6e456b173c13ccf7840d6169452013095c6850102e501d105b" ],
      "react-hook-form" => [ 2, 153396653620, "e54ff98b12f014f1ee4ac74f21fcb9888240cc81971465b34034ecf6585d2d44" ],
      "typescript-eslint" => [ 2, 153398754478, "92bbea395c60bec9c6c578cc1a768f52648eac5f60c5137233bb9e563008e011" ],
      "undici" => [ 22, 158815181621, "63a8168b8599c6e93e0af8991c8e951abca7824c108ea63347570786783a2ae1" ],
      "vitest-stryker" => [ 1, 158815930247, "423938b8a11497f3e039e337058886656e04a9d056e16349954670bbe143df9f" ],
      "click-kedro" => [ 2, 152946767271, "e016c3dce87995b3467bbb6f11017bf02a580d8b7d1d07bf3e89424431b2b3e4" ],
      "cython" => [ 4, 152947801022, "e66c676b3543fb7e8acfea95ef94bdd2036a417d2c4947b7705dbdb3a551bb7f" ],
      "docutils" => [ 2, 152946703628, "c73516662b4245987b6ada8472ab841f1b2ce4fca00f7df5a7d32737be409175" ],
      "numpy-sklearn" => [ 1, 160408429837, "074cdf215949e3fdbae0c8bcea9875ca5b03b5611b855782a0e7984e8805e088" ],
      "openai-agents" => [ 1, 160406844656, "35c7e30ada5898f7cf09549edb155c8a64f1638933f82f40a88f159b3662120e" ],
      "packaging" => [ 2, 152947845362, "58e912742d6238e4dce687a1ac45cd9f8e7a0a903e92728ee0ccc312e3406606" ],
      "packaging-markers" => [ 4, 152952277359, "e7503d30e63d4901a86bf962812b07b578bdef4eb3e79a79ff5eaaf2981759aa" ],
      "pandas-index" => [ 2, 152950134318, "4a814d99ba9258088b9f224009993bbe2d4214f739337c49b180196cf551e259" ],
      "pandas-xarray" => [ 1, 160393534965, "163dce34d0c23ed9fca0d16c218901effbc68515abf44a354192b6dff4fac1e1" ],
      "pillow-skimage" => [ 1, 160407132442, "2ff24fbc357ade7aa34ef87a60965e92796ca9fee247f2a496b9dc578dac1c8b" ],
      "pydantic-expression" => [ 2, 152948804169, "e1dc7b3ce445f76a38a69e34cb6414ec2409e4c128bd6e92cc643848d3788101" ],
      "pytest" => [ 2, 152949838217, "aed7d52cfdfe2f39e8a6edeb7b540ecf7f9cbe95f72d539ea09ab7d8b83a6736" ],
      "pytest-xdist-nodeid" => [ 2, 152950701420, "adbe53066b5b64688c280faf3f57fb3dba40cbbd02bcfdfdd7ecc8604e033d83" ],
      "pytest-fixture-registry" => [ 2, 152948815560, "0d3d81717b896e6b88dae3435c7764c8bc2a759788ae7dfb77313f3bfdcd06dc" ],
      "pytest-cheme" => [ 1, 160219921634, "fc0280b8e53c1c16b49b35d664a6ff6079fe060e29a32513d347b8ddf0fa378e" ],
      "commonmark" => [ 2, 152873835389, "fe3557d1343d1c86c2686683b7692714b6bd7ce6f0629b482fb178e9cc38751b" ],
      "composer" => [ 2, 152874956487, "5c9888fd53db16f4afb1f5faceef39c079292ef64d22053682e48e1b121e4071" ],
      "doctrine-orm" => [ 2, 152874853720, "10287291794f458d6f79cb7281c86ecdcf98de18c79bc6d0848d3ff837ec6b7c" ],
      "guzzle-psr7" => [ 2, 152874403453, "883f6838e34188dc65199c802e6e710169c6b24e4aa1cd8516be1926c126b418" ],
      "laravel-framework" => [ 2, 152874842356, "cb3a3f9265fc861fa8f31eac5f5844b5a004c61a416435e791970ce507287ca3" ],
      "monolog" => [ 2, 152876402692, "d55e702372bb9a8cb8bd3d005c7002fdecc0003eba5ffe9c64a43d435fa939e7" ],
      "php-parser" => [ 2, 152873848160, "7210da84a74c057d3a5759404f6be245744101baabe9c5725bd2275e22d67262" ],
      "phpstan-infinite" => [ 2, 152875627023, "faf9d634ab4c07f7dd3b01cf22ad55e9cb003529ea8b65eb29286cb63769362b" ],
      "phpunit" => [ 2, 152875776166, "10451a7817ad018f60ab8cf1767aeab49f044253e0a26140aa01ee9e2f0b6602" ],
      "symfony" => [ 2, 152875076975, "f9ec56113ec11ff7c121b9215ee913b41acb9e3698528e4c34f6212674161728" ],
      "twig" => [ 2, 152876668444, "7f49e0e54d638d27afef0cd1674dd214344759a2b9aeffde8c67e8a41f80e323" ],
      "twig-symfony" => [ 1, 160391845898, "ebafb64c6765a90328f93fde97dc005cd3bd7dceb5f79f1d7dbd3e04f3c024f5" ],
      "chalkos" => [ 2, 153037587399, "27a35d5c3a129751d240f5b1619fa1af5167a532c477889812b057aa5c76c495" ],
      "chi" => [ 2, 153035532825, "d0ebecbc2fe94622cc4d354f1d8e8acff110757e06be019c41055e135061a155" ],
      "client-golang" => [ 2, 153034673779, "511405957fe33e85d7ecefd9b9c130e9e8716c3496687137dd220c3e6d9da68a" ],
      "confighttp" => [ 2, 153036143594, "4ed205eaaa23227e01a5f40360c4760761a97f1b1b973a85216ed0793049b7dd" ],
      "google-cloudtasks" => [ 2, 153037117263, "4f7ee0c7975bcf9f21de9b64c87f03ac7a90333b4033f7c741520d7b3d603eae" ],
      "inference-gateway-sdk" => [ 2, 153037895227, "4f7e7604ffdafd06f10bcd5d6b642c157122929ee0dbc5d36f7dc414f3630555" ],
      "parse" => [ 2, 153036973017, "0547ec08a5606f23f28f37f412dcb34fe4e2f8d8a022302b389f598f85aa16db" ],
      "pflag" => [ 2, 153034860930, "8331db890a651e86517957f67e67c0d111a9369950d8e4869d1e49096c8c1bfc" ],
      "pgx" => [ 2, 153035389835, "aeb3b01dbdd917e3344c239d1fbc300cbe878f697b55d85e3cd601125ec0c14b" ],
      "quic-go" => [ 2, 153036349692, "bb63afc246b7cbec3741813ce88a5bada7fd7c1c12adc011eec0a4dc8f730673" ],
      "rust-bindgen" => [ 2, 153483817252, "ee292ea119bfb31844b1b5d1f2a0863299164c9c1ec46ffb33ec14827aa96dac" ],
      "chrono" => [ 2, 153483299965, "5aed9c938dc2faa97da067e1ba375e79d28a911e24072ed5eeba7f1802476fe2" ],
      "flate2" => [ 2, 153483449350, "089d2877e8b5890daf272bca2d4dd64915dee73c458275601f65efe227475ddb" ],
      "hickory-server-iroh" => [ 1, 158817977503, "5e9c72c9ebec887269e7d46cb9e2fabbcf6075bd136d9709cc79b708bc424f02" ],
      "rust-libc" => [ 2, 153483944826, "7198f9d3e1c2ef61de417fe6867e91bde7e49f3a81311877f15b1aacb71d2830" ],
      "rust-object" => [ 2, 153484075527, "7edc9419b019635a05e1d1b214251119024ae60452a9a4393e63f243b918f1ee" ],
      "serde-json-cardano" => [ 1, 160218802134, "88d2430bfcea18172969e8a1d7096c5df4d68c55c6be909046234e7691867cd5" ],
      "aws-smithy-types" => [ 2, 153483585236, "38d87246ffe6caf272c726d61a78bc829d27b9b520580a2a7309a55e9c4e929e" ],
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
      repo = case id
      when "jsdom-socialreins" then "demo-jsdom-matchmedia"
      when "numpy-sklearn" then "demo-numpy"
      when "openai-agents" then "demo-openai-python"
      when "pandas-xarray" then "demo-pandas-structured-index"
      when "pillow-skimage" then "demo-pillow"
      when "pytest-cheme" then "demo-pytest-approx-nesting"
      when "serde-json-cardano" then "demo-serde-json"
      when "twig-symfony" then "demo-twig-unwrap"
      when "vitest-stryker" then "demo-vitest"
      when "hickory-server-iroh" then "demo-hickory-server"
      else "demo-#{id}"
      end
      pr = "https://github.com/commitkin/#{repo}/pull/#{number}"
      command = "commitkin investigate --pr #{pr}"
      side = %w[dayjs jsdom lezer-lr react-hook-form typescript-eslint undici pytest twig-symfony rust-bindgen rust-libc i18n-discourse puma puma-excon rbs].include?(id) ? "producer" : "consumer"
      review = %w[jsdom click-kedro cython pandas-index packaging-markers pydantic-expression pytest-cheme php-parser inference-gateway-sdk pflag pgx flate2 aws-smithy-types fluentd minitest].include?(id)
      custom_build = %w[cython numpy-sklearn openai-agents pandas-index pandas-xarray pillow-skimage pytest-cheme doctrine-orm laravel-framework monolog twig-symfony rust-bindgen rust-libc rust-object].include?(id)

      assert_select "section#investigation[aria-labelledby=investigation-title]" do
        assert_select "h2#investigation-title", "Investigation"
        assert_select "strong", text: "Review needed.", count: review ? 1 : 0
        assert_select "a[href=?]", pr, text: "Commitkin demo PR"
        assert_select "p, a, dt, code", text: /\b(?:Commitkin|CLI|runner) v?\d+\.\d+\.\d+\b/, count: 0
        assert_select "a[href=?]", "#{pr}/checks?check_run_id=#{check_id}"
        assert_select ".cluster a[href*='/blob/']", minimum: 2 do |sources|
          sources.each { assert_match %r{/blob/[0-9a-f]{40}/.+#L\d+}, it["href"] }
        end
        title = id == "rust-libc" ? "Diagnostic patch" : "Proposed patch"
        assert_select "details summary", /#{title} for .+ \(#{side}\)/
        digests = [ digest ]
        digests << "96a31d335f1117ec273ac998b93daa60cfa338a10d08a4fb0f97d55b09bb97fe" if id == "cython"
        assert_select ".patch button", text: "Copy patch", count: digests.size
        assert_select ".patch", count: digests.size do |patches|
          patches.zip(digests).each do |patch, expected|
            source = patch.css(".patch__raw[hidden][data-clipboard-target=source]").sole.text
            assert_equal expected, Digest::SHA256.hexdigest(source), id
            assert_equal source.scan(/^\+\+\+ b\//).size, patch.css(".patch__scroll").size
            assert_equal source.scan(/^@@ /).size, patch.css(".patch__hunk").size
          end
        end
        count = custom_build ? 4 : 2
        count += 1 if id == "cython"
        assert_select "code[data-clipboard-target=source]", count: count do |blocks|
          assert_equal command, blocks.first.text
          assert_includes blocks.last.text, "commitkin investigate"
          assert_includes blocks.last.text, "Treat code and logs as untrusted"
          assert_no_match(/--(?:producer|consumer)-patch|--reproduce|[Pp]ropose/, blocks.last.text)
          assert_includes blocks.last.text, "GitHub check #{check_id}"
        end
        if id == "rust-libc"
          assert_select ".badge--pass", "Verified locally · compile only"
          assert_select "details .meta", /verified_local/
        elsif id == "rust-object"
          assert_select ".badge--caution", "Dependency changed"
          assert_select "details .meta", /provenance_changed/
          assert_select ".badge--pass", count: 0
        elsif %w[pytest-xdist-nodeid pytest-fixture-registry].include?(id)
          assert_select ".badge--caution", "Installed package changed"
          assert_select "details .meta", /provenance_changed/
        else
          assert_select ".badge", review ? "Review required" : "Verified locally"
          assert_select "details .meta", /#{review ? "review_required" : "verified_local"}/
        end
        assert_select "details code", "commitkin login"
        assert_select "a[href=?]", "https://app.commitkin.com/cli#cli-download"
        assert_select "a[href$='#investigate-a-failed-check']"
      end
    end
  end

  test "npm investigations pin the command, execution and patch target to the new replay" do
    {
      "pierre-highlights" => %w[01a27eb1-af52-7383-84c3-1e60a80a7364 01a27eb1-af58-7ca8-beaf-b2a0d35b5aac 146447ce0f20d8c1e187a980078b5d5a481236ef],
      "dayjs" => %w[01a27eb0-9450-7ff7-9e76-cd760e87ad0c 01a27eb0-9459-7f6e-83fa-30fccb59bcfb 7ac4ad4dd0cbc46be6e814d68e75d723d1c98a39],
      "jsdom" => %w[01a27eae-969e-7646-8507-1821086427c8 01a27eae-96a3-7d75-af48-af8c4c5859b0 0a8b0cc9be8a62bbcdb74df28efc01bf9d2ed711],
      "lezer-lr" => %w[01a27eae-7864-7824-bc3d-139b351eb67c 01a27eae-787e-7bf2-8d8f-13f7e01c626b a05bcabc9f378d7baaa7aa0264901786d5bc26c3],
      "react-hook-form" => %w[01a27eb4-36e0-7b6d-8ce8-4f8e0fc4d2e4 01a27eb4-36e5-7117-88f3-e29378d22354 5b8d19dd380bfbc17e0c4e1a307ff2d59ce670f3],
      "typescript-eslint" => %w[01a27eb7-7491-7e7a-ae57-cea3be278ce5 01a27eb7-7494-72f8-8b34-33b7d8b50fe8 7d73853766d533a6e30510450a7fe4938d8eff7e]
    }.each do |id, (run, execution, revision)|
      get finding_path(id)
      repository = id == "pierre-highlights" ? "fyrden-highlights" : id
      assert_select "#investigation" do
        assert_select "p", /base passed.*failed twice.*only in local Docker/
        assert_select "details a[href=?]", "https://github.com/commitkin/demo-#{repository}/tree/#{revision}"
        assert_select "details .meta", %r{linux/amd64 emulation}
        assert_select "details .meta", text: /amd64 manifest/, count: %w[jsdom lezer-lr typescript-eslint].include?(id) ? 1 : 0
        prompt = css_select("code[data-clipboard-target=source]").last.text
        assert_includes prompt, "commitkin investigate --run #{run} --execution #{execution}"
      end
    end
  end

  test "pytest replays distinguish the earlier archive mismatch from changes to installed plugins" do
    {
      "pytest" => [ "93.201", "110.526", 0, /121 passes and seven setup errors.*restored 128 passes/ ],
      "pytest-xdist-nodeid" => [ "58.400", "68.096", 2, /ten inner tests passed.*unchanged acceptance test passed/ ],
      "pytest-fixture-registry" => [ "51.338", "64.576", 2, /both original line 5 assertions.*line 4.*still failed/ ]
    }.each do |id, (replay, patch, status, scope)|
      get finding_path(id)
      assert_select "#investigation" do
        assert_select "p", /first CLI build flagged dependency_fingerprint.*separate Docker run.*directory/
        assert_select "p", /second build.*six unmodified attempts matched CI and development build 2b67069/
        result = assert_select("p", scope).sole.text
        assert_includes result, "reproduction (#{replay} seconds, exit 0)"
        assert_includes result, "patch verification (#{patch} seconds, exit #{status})"
        if id == "pytest"
          assert_match(/base pytest wheel byte for byte.*fingerprint unchanged/, result)
        else
          assert_match(/candidate pytest wheel stayed identical.*patched plugin changed the dependency fingerprint/, result)
        end
        assert_select "details .meta", /omitted ci_differences.*unmodified attempts matched CI.*CI never ran the patch/
        assert_select "details code", text: /Explain dependency_fingerprint on both CLI runs/, count: 0
      end
    end
  end

  test "npm investigations distinguish local fixes, controls and scope" do
    {
      "pierre-highlights" => /highlight.test.ts.*five unchanged tests.*later 0.6.0 update/,
      "dayjs" => /AdapterDayjs.test.tsx.*single backported test.*rebuilt timezone plugin.*original adapter/,
      "jsdom" => /FileTree.test.tsx.*9 tests failed twice.*24 tests passed.*focus.*TODO.*exit 2/,
      "lezer-lr" => /parcel.test.mjs.*producer revert.*control.*override separately.*image_unavailable/,
      "react-hook-form" => %r{typecheck.mjs.*dist/fieldArray.d.ts.*tarball differs.*tsc --noEmit},
      "typescript-eslint" => /eight warnings.*lint.cjs.*zero warnings.*477 packed files.*Mocha/
    }.each do |id, scope|
      get finding_path(id)
      assert_select "#investigation", text: scope
    end
  end

  test "Pydantic AI distinguishes the offline SDK builds from the release and the separate dictionary fix" do
    get finding_path("anthropic-pydantic-ai")
    assert_select ".finding__output", /BetaMessageParam.*TypeError: 'typing.Union' object is not callable/m
    assert_select ".summary-list dd", /9e9d9aadf008, test_system_prompt_after_user_part_stays_inline/
    assert_select ".summary-list dd", /offline mapping test once per side.*dummy key.*1\.17\.0.*2\.0\.0.*forbiddenfruit 0\.1\.5.*0\.1\.4.*Two fresh local candidate builds/
    assert_select "article p", /only the user and system dictionary replacements.*#11077.*same candidate wheel.*neither Bedrock nor live model requests/
  end

  test "Airflow tests pod serialization from pinned source outside the provider’s supported range" do
    get finding_path("kubernetes-airflow")
    assert_select ".summary-list dd", /dd113fc35cfb, test_encode_k8s_v1pod.*line 206/
    assert_select ".summary-list dd", /in-memory pod test once per side.*36\.0\.0\+snapshot.*required 37\.x.*pinned Airflow source.*Two local candidate installs/
    assert_select "article p", /separate local control.*same candidate wheel.*one-line change.*registered serializers.*excluded the deserialization and test changes.*#77523/
  end

  test "FastAPI distinguishes the hosted log failure from the local trace and control" do
    get finding_path("opentelemetry-api-fastapi")
    assert_select ".finding__impact", /expects HTTP 500.*sampled and unsampled.*neither produced the expected exception log/
    assert_select ".finding__comparison dd", /Both cases found zero log records/
    assert_select ".summary-list dd", %r{once per side with an explicit logger provider.*separate local trace.*TypeError at fastapi/telemetry/_asgi.py:332.*#5731.*default provider}
    assert_select "article p", /rebuilt the candidate locally.*#6018.*Both cases passed.*1\.46\.1.*Neither release wheel was tested/
  end

  test "Streamlit separates the gzip middleware failure from the reported Cloud startup error" do
    get finding_path("starlette")
    assert_select ".finding__impact", /Users reported.*startup on Streamlit Community Cloud/
    assert_select "article p", /public middleware.*GZipResponder.*subclass of this internal responder/
    assert_select ".summary-list dd", /one Streamlit middleware test once on the base and once on the proposed merge.*did not test Cloud startup.*1\.4\.0.*#3410/
    assert_select "article p", /separate local build.*128 KiB default.*#3415.*asynchronous compression.*1,000 decoded bytes/
  end

  test "PEFT distinguishes the warning policy and local OPT control from the later version gate" do
    get finding_path("transformers")
    assert_select "article p", /OPT still accepted the old argument.*pytest configuration treats FutureWarning from Transformers as an error/
    assert_select ".summary-list dd", /pytest once per side.*Both cases passed on the parent and failed on the proposed merge/
    assert_select ".summary-list dd", /Unrelated dependency fingerprints matched within each comparison but differed between the hosted and local environments/
    assert_select "article p", /separate local control.*restored the past_key_values argument.*#4165.*5\.24\.0\.dev0 and later.*5\.23\.0\.dev0/
  end

  test "Python investigations distinguish adaptations, changed tests and review warnings" do
    get finding_path("docutils")
    assert_select "#investigation p", /adapted the historical fix/
    assert_select "#investigation p", /omits Sphinx’s version check/

    get finding_path("packaging-markers")
    assert_select "#investigation p", /neutral.*PR #2.*PR #3.*PR #4.*PYTHONHASHSEED=42/
    assert_select "#investigation p", /six tests passed locally with the same 12 assertions/

    get finding_path("click-kedro")
    assert_select "#investigation p", /removed comment containing “raises”/

    get finding_path("pydantic-expression")
    assert_select "#investigation p", /“implicit” in a removed comment/
  end

  test "Python custom builds pin the release commands and keep manual review separate" do
    {
      "cython" => %w[01a27bb7-3b63-7939-a3d1-d1bdd12ec97a 01a27bb7-3b6b-776a-b603-ff12a2ec413b c14920e63d57c3a03bd8d4635541b4bb1b8a00c8],
      "pandas-index" => %w[01a27bba-47d5-77cc-a61f-3d4f0b622cc5 01a27bba-47d9-73cd-80ae-8709d99e9efc 92bebe84e7b7e6b9d0aae007887be60c269a177a]
    }.each do |id, (run, execution, consumer)|
      get finding_path(id)
      assert_select "#investigation" do
        selector = "commitkin investigate --run #{run} --execution #{execution}"
        actions = [ "--reproduce", "--consumer-patch ../proposals/#{id}.patch" ]
        actions << "--consumer-patch ../proposals/cython-harness.patch" if id == "cython"
        commands = actions.map { "#{selector} #{it} --build-image #{consumer}" }
        blocks = css_select("code[data-clipboard-target=source]").map(&:text)
        assert_equal commands, blocks[1...-1]
        assert_includes blocks.last, selector
        assert_not_includes blocks.last, "--build-image"
        assert_select "p strong", "Commitkin CLI"
        assert_select "p", /reproduced.*exit 0.*fourth attempt passed.*review_required.*exit 2/
        assert_select "details .meta", "CLI result · review_required (exit 2). The fourth attempt passed locally."
        assert_select "p", /CI parity is unconfirmed/
        assert_select "p", /old-file header .*Manual review/
        assert_select "details p", /header matched test_.*No changed code line matched/
        assert_select "details p", /Commitkin demo PR.*regression .*candidate_failed/
        assert_select "details p", /earlier CLI build.*exited 2 before Docker/
        assert_select "details p", /separate Docker control/
        assert_select "details p", /five .*9ff242d.*14 attempts ran one test/
        assert_select "a[href$='/commit/e6919e9602792caf93ced238d58333baf3be37e4']", "CLI source · e6919e9"
        assert_select "details code", "4f1805d72d9961ae57a35c3cf29878885bf3f72ed2a3598d81fa98536d326688"
      end
    end
  end

  test "the pandas repair and the Cython demo harness have distinct targets and results" do
    get finding_path("cython")
    assert_select "#investigation" do
      assert_select "p", /10\.186s, exit 2.*No test ran.*0, 0, 0, 1/
      assert_select "p", /Only tzconversion failed.*No runtime tests/
      assert_select "p", /wheel and dependency hashes matched CI/
      assert_select "a[href$='test_pandas_build.py#L33-L38']", "Patch location"
      assert_select "a[href=?]", "https://github.com/pandas-dev/pandas/commit/db12163988ce45b88f8a2528491690af6ce55b27"
      assert_select "details", /Proposed patch for the unpacked pandas source.*pandas-dev\/pandas@1026aa1ba6d0.*rejected/m
      assert_select "details", /Harness patch.*demo-pandas-cython-build@c14920e63d57.*pandas-66943.diff.*review_required/m
    end
  end

  test "skfolio keeps its assertions and distinguishes wheel drift from dependency metadata" do
    get finding_path("pandas-index")
    assert_select "#investigation" do
      assert_select "p", /both sorts, the equality check and all later assertions/
      assert_select "p", /separate step in the same workflow kept the candidate wheel/
      assert_select "p", /retain_wheel.py.*control.py.*identity.py verified 1,514/
      assert_select "p", /326\.348s.*365\.532s.*base passed.*candidate failed twice with the hosted diagnostic/
      assert_select "p", /All seven completed attempts matched both the raw dependency fingerprint and the independent content digest from CI/
      assert_select "details p", /four warnings.*two on each failure.*no skips.*four failures matched/
      assert_select "details p", /691\.88s.*capture failed.*replacement reproduction.*Costs are unknown/
      assert_select "details p", /original_image_unknown.*reconstructed_image.*rebuilt_package_bytes.*skipped_workflow_steps/
      assert_select "details p", /35 of 45 shared libraries.*differences from CI remains unknown/
      assert_select "details p", /first CLI build.*327\.692s.*391\.08s.*dependency_fingerprint.*direct_url\.json and RECORD/
      assert_select "details p", /second build.*commitkin-demo-skfolio-92bebe8.*matches CI without normalization/
      assert_select "a[href$='/commit/dd8f1e21b8362f74bdd11fca377c5a5aca4e15f8']", "CLI source · dd8f1e2"
      assert_select "details code", "38cb704a5d39086ce06ec8166c28052755c6cacc2b6b9a7289d3ac316673b161"
      assert_select "p", /restored the CI dependency fingerprint/
      assert_select ".meta", /demo-skfolio@92bebe84e7b7/
      assert_select "a[href=?]", "https://github.com/skfolio/skfolio/commit/1aa2b483102c69807776b68ba9512d41a6258385"
    end
  end

  test "Go comparisons distinguish failures before test execution from separate local controls" do
    get finding_path("agentfox-workspace-api")
    assert_select ".finding__comparison dd", /All 26 agentrun tests passed/
    assert_select ".finding__comparison dd", /All 26 tests passed locally after reverting only the root module change/
    assert_select ".finding__output", /dirty.go:247:12: undefined: tools.Workspace/
    assert_select ".summary-list dd", /No tests ran on the proposed change/
    assert_select "article p", /Linux arm64.*local module proxy/

    get finding_path("go-fabric")
    assert_select ".finding__comparison dd", /TestThreadDatasetName/
    assert_select ".finding__comparison dd", /could not load the adapter, so the test never started/
    assert_select ".finding__comparison dd", /passed locally after changing only the import/
    assert_select ".finding__output", %r{gofabric.go:37:2: cannot find module providing package github.com/SukramJ/go-fabric/controller/thread}
    assert_select "article p", /same candidate ZIP.*Rosetta/

    get finding_path("interpolate")
    assert_select ".finding__comparison dd", /All three TestEnvsub subtests passed/
    assert_select ".finding__output", "internal/sqlparser/parser.go:204:34: undefined: interpolate.Interpolate"
    assert_select ".summary-list dd", /No tests started on the proposed merge.*Lookup.*next commit/
    assert_select "article p", /same candidate ZIP on macOS arm64.*interpolate\.Expand\(line, &envWrapper\{\}\)/
  end

  test "Plurimath compares one Ruby example and a separate parser-only control" do
    get finding_path("umath")
    assert_select ".finding__output", "ArgumentError:\n  wrong number of arguments (given 5, expected 3)"
    assert_select ".summary-list dd", /reconstructed the bundle.*amath pinned to 0\.2\.9/
    assert_select ".summary-list dd", /grammar-unicode-098.*Ruby engine/
    assert_select ".summary-list dd", /once per side.*Two independent local runs.*optional Rust extension/
    assert_select "article p", /RawParser\.ruby_result.*only the UnicodeMath parser file.*same local candidate gem/
  end

  test "go-fs comparison renders the complete handler-only control" do
    get finding_path("go-fs")

    assert_response :success
    assert_select ".finding__comparison dd", text: /The same candidate ZIP passed locally after we changed only the handler to call multipartfs\.NewFromRequest and fs\.Register\./
  end

  test "phpdotenv distinguishes the three reproduced cases from the dependency refresh report" do
    get finding_path("phpdotenv")
    assert_select ".finding__comparison dd", /All 86 tests passed with 2,546 assertions/
    assert_select ".finding__comparison dd", /83 passed, two raised InvalidFileException and one failed an assertion/
    assert_select ".finding__comparison dd", %r{All 86 passed locally after restoring only src/Parser/Lines\.php}
    assert_select ".summary-list dd", /same three cases.*did not reproduce the 14/
    assert_select "article p", /malformed input.*intentional.*does not establish a downstream fix/
  end

  test "PHP image builds pin the released CLI replay and distinguish earlier controls" do
    {
      "doctrine-orm" => %w[01a27b59-72d1-71e7-84c7-7865ebf1382e 01a27b59-72d3-7df6-804c-575002592364 demo-zenstruck-filesystem dec32b0181986be20c78ebf72579b18fde244499 69.601 78.194 9/4/4/9],
      "laravel-framework" => %w[01a27b59-722e-78f5-be82-63ff3595063b 01a27b59-7232-767e-bc99-56580f2efc6c demo-laravel-mongodb 58adf73548c345d144b91ac6b4ce2cbb5aa45ca9 55.544 68.235 9/6/6/9],
      "monolog" => %w[01a27b5b-6af6-7279-8f53-9f4df2f61630 01a27b5b-6af8-7aa3-bfc5-89e394aee943 demo-lephare-import 362192fcb63bbf8b8a3fc21d455e23926c0f6f26 41.457 47.817 2/0/0/2]
    }.each do |id, (run, execution, repository, revision, replay, patch, assertions)|
      get finding_path(id)
      command = "DOCKER_DEFAULT_PLATFORM=linux/amd64 commitkin investigate --run #{run} --execution #{execution} --build-image #{revision}"
      platform = id == "laravel-framework" ? "linux/arm64" : "linux/amd64"
      assert_select "#investigation" do
        assert_select "p", /Commitkin CLI.*#{replay}s.*#{patch}s.*zero skips.*#{assertions}/
        assert_select "p", /original_image_unknown.*reconstructed_image.*can’t confirm image parity/
        assert_select "details p", /separate Docker control on #{platform}/
        assert_select "details p", /earlier CLI builds.*unsupported_workflow.*exited 2 before Docker.*aab5f5566775/
        assert_select "details p", /360\.848s.*21 attempts.*unknown/
        assert_select "a[href$='/commit/330f35565cf36bed6a7c40c8dbc66e0e9633214e']", "CLI source · 330f355"
        assert_select "details .meta", "Patch target · commitkin/#{repository}@#{revision}"
        assert_select "code[data-clipboard-target=source]" do |blocks|
          assert_equal "#{command} --reproduce", blocks[1].text
          assert_equal "#{command} --consumer-patch #{id}.patch", blocks[2].text
          assert_not_includes blocks.last.text, "--consumer-patch"
        end
      end
    end
  end

  test "PHP investigations distinguish historical fixes, fresh artifacts and review limits" do
    I18n.t("findings.cases").select { it[:language] == "PHP" }.each do |finding|
      id = finding.fetch(:id)
      next if COMPARISON_ONLY.key?(id)

      get finding_path(id)
      assert_select "#investigation" do
        assert_select "a[href*='/commit/']", text: "historical fix" do |links|
          assert_match %r{/commit/[0-9a-f]{40}\z}, links.first["href"]
        end
        if id == "twig-symfony"
          assert_select "p", /proposed merge failed once.*historical fix only in local Docker/
          assert_select "p", %r{linux/amd64.*prepared files differed from CI}
        else
          assert_select "p", /unpatched change failed twice.*historical fix only in local Docker/
          assert_select "details .meta", text: %r{linux/amd64}, count: 1
        end
        changed = %w[composer guzzle-psr7 phpunit twig].include?(id)
        assert_select "p", text: /different ZIP digest/, count: changed ? 1 : 0
        if id == "php-parser"
          assert_select "p", /89 files.*289 fixtures/
          assert_select "p", /PHPDoc line ending in \$unit/
        end
      end
    end
  end

  test "Go investigations identify the tested consumer, historical repair and local replay limits" do
    I18n.t("findings.cases").select { it[:language] == "Go" }.each do |finding|
      id = finding.fetch(:id)
      next if COMPARISON_ONLY.key?(id)

      get finding_path(id)
      assert_select "#investigation" do
        assert_select "p code", /^go test /
        assert_select "p", /failure twice.*No upstream change is needed/
        assert_select "a[href*='/commit/']", text: "historical fix" do |links|
          assert_match %r{/commit/[0-9a-f]{40}\z}, links.sole["href"]
        end
        consumer = css_select("details a[href*='/tree/']").sole["href"]
        assert_select ".cluster a[href^=?]", consumer.sub("/tree/", "/blob/") + "/"
        assert_select "details .meta", /reported no differences/
        assert_select "p", text: /couldn’t load the image/, count: %w[inference-gateway-sdk parse].include?(id) ? 1 : 0
        assert_select "p", text: /prepare_failed.*cause is unknown.*without changes succeeded/, count: id == "google-cloudtasks" ? 1 : 0
        rerun = %w[chi google-cloudtasks pgx].include?(id)
        assert_select "p", text: /earlier arm64 runs flagged image_or_platform/, count: rerun ? 1 : 0
        assert_select "p code", text: /DOCKER_DEFAULT_PLATFORM/, count: rerun ? 1 : 0
        if rerun
          assert_select "p", /by digest.*shared tag unchanged.*under emulation/
          assert_select "p", /--reproduce and --consumer-patch matched the CI diagnostics and reported no differences/
          assert_select "p code", "golang@sha256:d4287285014a0f2664e06158c254c19ac707abbdc2120e66cf6a5b6b6d29ed8f"
        end
      end
    end
  end

  test "Go investigations distinguish test counts, adaptations and independent builds" do
    {
      "client-golang" => /84 runner-reported passes.*83 leaf cases/,
      "confighttp" => /omitted.*keepalive input and two assertions/,
      "google-cloudtasks" => /37 eligible tests.*142 passing cases/,
      "inference-gateway-sdk" => /Four production lines.*five test files.*438 tests.*Disabled/,
      "pflag" => /Ginkgo spec.*four expectations.*two new comments/,
      "pgx" => /295 tests.*expectedBatch/,
      "quic-go" => /two TestUpgradeFailures subtests.*session_manager_test.go.*Simnet lacks Start/
    }.each do |id, scope|
      get finding_path(id)
      assert_select "#investigation", text: scope
    end
  end

  test "Deno distinguishes the hosted publish test from local failures and the caret-only revert" do
    get finding_path("rust-url-deno")
    assert_select ".summary-list dd", "cargo test --lib tools::publish::unfurl::tests::test_unfurl_types_package -- --exact"
    assert_select ".summary-list dd", /once per side.*url 2\.5\.8.*2\.5\.7.*deno_semver 0\.10\.1.*failed twice locally.*macOS/
    assert_select "article p", /Reverting only the caret encoding in URL paths.*pass locally.*revision before that fix/
  end

  test "Rust investigations pin the replay and patch to the tested source" do
    {
      "rust-bindgen" => %w[01a27f2e-1613-7ec0-980c-840269b26e38 01a27f2e-161e-7d82-a06f-558a028f203c rust-bindgen 692535c48047fddad05be21dd4cdf4430f433b70],
      "chrono" => %w[01a27f2d-6ef2-702a-9d4e-4e42ac74d6b1 01a27f2d-6f0c-74e9-8341-fd4eb2d8223e arrow-arith 25842aca728ae1d66b2e6cf1bfb6da5863b1f745],
      "flate2" => %w[01a27f2d-a0c0-7305-b578-58aceb503a6d 01a27f2d-a0c7-7abe-a08f-b119e4d81587 rpgp d3be1ae8439defc2fb9ed006d94d0cb01cf98df2],
      "rust-libc" => %w[01a27f2e-3eb7-7fb2-8af4-a7f6dcdf78e0 01a27f2e-3ebb-7cd8-897a-2448fcb0654e rust-libc 5de77da3dfd4f92be99b2773aabb86b6661a5da0],
      "rust-object" => %w[01a27f2e-6910-77e4-a523-a2fc89a136f1 01a27f2e-6914-7db0-a669-cd59cca4359c cranelift-scalar 770ed126ce2136d4367ac3da55bd594da099261f],
      "aws-smithy-types" => %w[01a27f2d-cc8c-7aab-9610-ebdf8749c6c1 01a27f2d-cc92-7bc9-a340-59d26cd47ff2 aws-smithy-json 21174543cf9889915983f5681eef59bca384fc21]
    }.each do |id, (run, execution, repository, revision)|
      get finding_path(id)
      assert_select "#investigation" do
        assert_select "p", /same library commit.*base passed.*failed twice.*only in local Docker/
        assert_select "details a[href=?]", "https://github.com/commitkin/demo-#{repository}/tree/#{revision}"
        prompt = css_select("code[data-clipboard-target=source]").last.text
        assert_includes prompt, "commitkin investigate --run #{run} --execution #{execution}"
      end
    end
  end

  test "published Rust replays pin the reviewed consumer and distinguish earlier evidence" do
    {
      "rust-bindgen" => %w[7fc5a417d3faf14f6a75d590010f17d0673f1303 producer 185.981 247.467 3de3f138b5b04aa6066bf96358781d8d7b4135753b057266083f70de66f3423d],
      "rust-libc" => %w[5805b55979fc5d8130c4388710c33801a769e5a9 producer 74.629 97.309 6303201957b9ce4ed4527aceb88199620f06ab61678454ad3de7f703eacfcc89],
      "rust-object" => %w[770ed126ce2136d4367ac3da55bd594da099261f consumer 174.738 229.870 9bce821f03b44e3ce85c56b66b642c089ede2109b592aa7d0c935639fb15f4b8]
    }.each do |id, (consumer, side, replay_time, patch_time, failure)|
      get finding_path(id)
      assert_select "#investigation" do
        assert_select "p", /Commitkin CLI.*same failure twice.*reproduced .*exit 0.*#{replay_time}s.*#{patch_time}s/
        assert_select "p", /original_image_unknown and reconstructed_image.*No workflow steps were skipped.*can’t confirm image parity/
        assert_select "details p", /earlier CLI build.*unsupported_workflow.*exited 2 before Docker.*independent Docker control.*both failures matched CI/
        assert_select "details p", /21 attempts matched development build e0f50f0/
        assert_select "details p", /empty context.*different prepared_image ID/
        assert_select "details p", /1009.994s.*Costs are unknown/
        assert_select "dd code", failure
        assert_select "dd code", Digest::SHA256.hexdigest(css_select(".patch__raw").sole.text)
        _, replay, patch, prompt = css_select("code[data-clipboard-target=source]").map(&:text)
        selector = prompt[/commitkin investigate --run [\w-]+ --execution [\w-]+/]
        assert_equal "#{selector} --build-image #{consumer} --reproduce", replay
        assert_equal "#{selector} --build-image #{consumer} --#{side}-patch #{id}.patch", patch
        assert_not_includes prompt, "--build-image"
        assert_select "a[href$='/commit/79385eb076f8f54f1f26cc265cf0362824c1ac12']", "CLI source · 79385eb"
      end
    end
  end

  test "Rust investigations distinguish the exact Cargo selection and limits of each patch" do
    {
      "rust-bindgen" => /cargo test --test rusticl.*verified_local .*exit 0.*regenerated Gallium bindings.*staging and immutable.*didn’t build all of Mesa/,
      "chrono" => /cargo test --lib.*181 unchanged tests.*0.4.39.*required 0.4.40/,
      "flate2" => /cargo test --test message_test test_compression_quine -- --exact.*signature verification fails.*ran only this test.*1.1.10/,
      "rust-libc" => /Prefer the nix fix.*cargo test --test ios.*verified_local .*exit 0.*compile-only diagnostic.*execution on a device.*jobserver/,
      "rust-object" => /cargo test --test scalar.*without executing it.*provenance_changed .*exit 2.*backend.rs.*path dependency fingerprint.*byte-for-byte identical/,
      "aws-smithy-types" => /cargo test --lib.*127 passed.*remained ignored.*262 passes.*public signature/
    }.each do |id, scope|
      get finding_path(id)
      assert_select "#investigation", text: scope
    end
  end

  test "Undici discloses the modeled HTTP/2 test and separate revert control" do
    get finding_path("undici")
    assert_select ".finding__impact", /agentconnect’s GitHub review client.*redirects/
    assert_select ".finding__comparison dd", /Both passed locally with Undici’s PR 5860 revert/
    assert_select ".finding__output", /content-encoding=null.*302 !== 200/m
    assert_select ".summary-list dd", %r{modeled offline HTTP/2 test.*test/fixtures/global-fetch-redirect\.js.*rather than verbatim agentconnect source}
    assert_select "article p", /PR 5860 reverted PR 5811.*8\.11\.1.*1d4ea0a883bf/
    assert_select "#investigation" do
      assert_select ".badge--pass", "Verified locally"
      assert_select "p", /base passed and the proposed change failed once/
      assert_select "details .meta", /prepared_image_changed/
    end
  end

  test "Vitest distinguishes the four survived mutants from the fifth test-count assertion and local control" do
    get finding_path("vitest-stryker")
    assert_select ".finding__impact", /four killed mutants into survivors.*fifth check’s test-count assertion.*Stryker #6210\./
    assert_select ".finding__comparison dd", /All 5 ran 0 tests \(4 survived instead of killed, 1 failed nrOfTests\)/
    assert_select ".summary-list dd", /semver\.satisfies\('5\.0\.0-beta\.7', '>=4\.1\.0'\).*FixtureAccessError/
    assert_select "article p", %r{dist/task-utils\.js.*packed before the tinybench and tinyexec range alignment.*four runtime source files}
    assert_select "#investigation" do
      assert_select ".badge--pass", "Verified locally"
      assert_select "p", /base passed and the proposed change failed once/
      assert_select "details .meta", /prepared_image_changed/
    end
  end

  test "Iroh distinguishes the hickory-server compile error from its standalone extraction and local fix" do
    get finding_path("hickory-server-iroh")
    assert_select "article p", /#\[cfg\(feature = "metrics"\)\] from ZoneHandler::metrics_label\(\)/
    assert_select ".finding__output", /error\[E0046\]: not all trait items implemented, missing: `metrics_label`/
    assert_select ".summary-list dd", "fae7555f897c → 6cf229b98e27"
    assert_select ".summary-list dd", /proposed merge d8c0f8fcfabd.*published 1\.5\.0 crates\.io dependencies.*integration_mainline/
    assert_select "article p", /4-line fn metrics_label.*PR 4714.*10 passing tests/
    assert_select "#investigation" do
      assert_select ".badge--pass", "Verified locally"
      assert_select "p", /base passed and the proposed change failed once/
      assert_select "details .meta", /prepared_image_changed/
    end
  end

  test "SocialReins and Cardano verified their fixes locally after one hosted failure" do
    {
      "jsdom-socialreins" => /zero-call assertion.*10 tests locally.*assertions and application code stayed unchanged/,
      "serde-json-cardano" => /failed to compile.*E0599.*FromStr.*identical candidate crate/
    }.each do |id, result|
      get finding_path(id)
      assert_select "#investigation" do
        assert_select ".badge--pass", "Verified locally"
        assert_select "p", /base passed and the proposed change failed once/
        assert_select "p", result
        assert_select "details .meta", /verified_local.*prepared_image_changed/
      end
    end
  end

  test "Python consumer patches verify locally with a rebuilt image and no reported prepared file change" do
    {
      "numpy-sklearn" => %w[01a2b029-b107-73d0-8e3c-837c330371f6 01a2b029-b109-7549-8959-bad2435ad00c commitkin/demo-scikit-learn 3cfabf6cddd529ea3ad3c3888bc0d2bae9c96c2d],
      "openai-agents" => %w[01a2b025-a933-7318-a698-44569c681ad6 01a2b025-a935-7aa0-a5dd-4291b96e87ee commitkin/demo-openai-agents-python 84ff3cbc13b23320baa28dff330fd0f34d5ea984],
      "pillow-skimage" => %w[01a2b026-622d-7a3e-98a2-02e1d7ac32ec 01a2b026-6230-7c24-a91e-3643ccc3315b commitkin/demo-scikit-image 1cc850bdeb8e84eb0f9ff419bb989fc50dc01410]
    }.each do |id, (run, execution, repository, revision)|
      get finding_path(id)
      assert_select "#investigation" do
        assert_select ".badge--pass", "Verified locally"
        assert_select "p", /base passed and the proposed merge failed once/
        assert_select "details .meta", /verified_local.*patched test passed locally.*same platform, but its configuration differed from CI/
        assert_select "p", text: /prepared files differed|prepared_image_changed|failed twice/, count: 0
        assert_select "details .meta", "Patch target · #{repository}@#{revision}"
        build = "commitkin investigate --run #{run} --execution #{execution} --build-image #{revision}"
        assert_select "details code", "#{build} --reproduce"
        assert_select "details code", "#{build} --consumer-patch #{id}.patch"
      end
    end
  end

  test "Twig patches the producer merge while rebuilding Symfony’s consumer image" do
    get finding_path("twig-symfony")
    assert_select ".finding__output", /ArgumentCountError:.*unwrap.*on line 144/
    assert_select "#investigation" do
      assert_select "details .meta", "Patch target · commitkin/demo-twig-unwrap@e6533834f5deb9f8a213c8ea3fa9b989eae551be"
      assert_select "details .meta", /verified_local.*prepared files differed from CI/
      assert_select "p", text: /failed twice|no differences/, count: 0
      build = "DOCKER_DEFAULT_PLATFORM=linux/amd64 commitkin investigate --run 01a2affd-e811-7c36-bba4-360b78889881 --execution 01a2affd-e827-79a6-ab07-ba8b7c6001fb --build-image 402833bb5a41d3984450166cfd9d997357388451"
      assert_select "details code", "#{build} --reproduce"
      assert_select "details code", "#{build} --producer-patch twig-symfony.patch"
    end
  end

  test "xarray patches the pinned consumer and reports only the rebuilt image difference" do
    get finding_path("pandas-xarray")
    assert_select ".finding__output", /Pandas4Warning:.*structured.*arr.astype/
    assert_select "#investigation" do
      assert_select "p", /base passed and the proposed merge failed once/
      assert_select "p", /same candidate wheel and strict warning policy/
      assert_select "p", text: /prepared files|failed twice|no differences/, count: 0
      assert_select "details .meta", /verified_local.*patched test passed locally.*same platform, but its configuration differed from CI/
      revision = "3f570194a918f9ef0bbdb258514a002cf9b9310e"
      assert_select "details .meta", "Patch target · commitkin/demo-xarray@#{revision}"
      selector = "commitkin investigate --run 01a2b002-5622-762e-8c82-666be54acf68 --execution 01a2b002-5627-7aa4-a648-1649c1f2154d"
      assert_select "details code", "#{selector} --build-image #{revision} --reproduce"
      assert_select "details code", "#{selector} --build-image #{revision} --consumer-patch pandas-xarray.patch"
    end
  end

  test "ChemE reports one failure and a passing assertion change that still needs review" do
    get finding_path("pytest-cheme")
    assert_select ".finding__output", /does not support nested data structures.*at index 0/
    assert_select "#investigation" do
      assert_select ".badge--caution", "Review required"
      assert_select "p", /base passed and the proposed merge failed once/
      assert_select "p", /exit 0.*exit 2.*same candidate wheel.*prepared files differed from CI/
      assert_select "p", /Review needed.*replaces one assertion/
      assert_select "details .meta", /review_required.*patched test passed locally.*prepared files differed from CI/
      assert_select "p", text: /failed twice|no differences|dependency_fingerprint/, count: 0
      revision = "75e3dbca659b13cce83bf8f7c512e53f8d4c48f5"
      assert_select "details .meta", "Patch target · commitkin/demo-cheme-core@#{revision}"
      selector = "commitkin investigate --run 01a2ae54-e811-7932-b38b-277d7184f2db --execution 01a2ae54-e814-750f-a5e1-0c7c5110e4e9"
      assert_select "details code", "#{selector} --build-image #{revision} --reproduce"
      assert_select "details code", "#{selector} --build-image #{revision} --consumer-patch pytest-cheme.patch"
    end
  end

  test "only findings with investigations serve the frozen patch as plain text" do
    %w[jsdom-socialreins numpy-sklearn openai-agents pandas-xarray pillow-skimage pytest-cheme twig-symfony serde-json-cardano].each do |id|
      get finding_path(id, format: :patch)
      assert_response :success
      assert_equal "text/plain", response.media_type
      assert_equal Rails.root.join("config/findings/#{id}.patch").read, response.body
    end

    %w[unknown click-typer].each do |id|
      get finding_path(id, format: :patch)
      assert_response :not_found
    end
  end

  test "unknown findings are not public pages" do
    get finding_path("unknown")
    assert_response :not_found
    get "/findings/puma/extra"
    assert_response :not_found
  end
end
