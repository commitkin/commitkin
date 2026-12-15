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
        assert_select "#investigation", count: %w[Python PHP Go Ruby].include?(finding[:language]) ? 1 : 0
      end
    end
  end

  test "public investigations preserve the tested diffs and point to the matching replay" do
    # PR number, App check and SHA-256 of the proposal tested locally.
    replays = {
      "click-kedro" => [ 2, 152946767271, "e016c3dce87995b3467bbb6f11017bf02a580d8b7d1d07bf3e89424431b2b3e4" ],
      "cython" => [ 4, 152947801022, "e66c676b3543fb7e8acfea95ef94bdd2036a417d2c4947b7705dbdb3a551bb7f" ],
      "docutils" => [ 2, 152946703628, "c73516662b4245987b6ada8472ab841f1b2ce4fca00f7df5a7d32737be409175" ],
      "packaging" => [ 2, 152947845362, "58e912742d6238e4dce687a1ac45cd9f8e7a0a903e92728ee0ccc312e3406606" ],
      "packaging-markers" => [ 4, 152952277359, "e7503d30e63d4901a86bf962812b07b578bdef4eb3e79a79ff5eaaf2981759aa" ],
      "pandas-index" => [ 2, 152950134318, "4a814d99ba9258088b9f224009993bbe2d4214f739337c49b180196cf551e259" ],
      "pydantic-expression" => [ 2, 152948804169, "e1dc7b3ce445f76a38a69e34cb6414ec2409e4c128bd6e92cc643848d3788101" ],
      "pytest" => [ 2, 152949838217, "aed7d52cfdfe2f39e8a6edeb7b540ecf7f9cbe95f72d539ea09ab7d8b83a6736" ],
      "pytest-xdist-nodeid" => [ 2, 152950701420, "adbe53066b5b64688c280faf3f57fb3dba40cbbd02bcfdfdd7ecc8604e033d83" ],
      "pytest-fixture-registry" => [ 2, 152948815560, "0d3d81717b896e6b88dae3435c7764c8bc2a759788ae7dfb77313f3bfdcd06dc" ],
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
      side = %w[pytest i18n-discourse puma puma-excon rbs].include?(id) ? "producer" : "consumer"
      review = %w[click-kedro packaging-markers pydantic-expression php-parser inference-gateway-sdk pflag pgx fluentd minitest].include?(id)
      separate_control = %w[cython pandas-index doctrine-orm laravel-framework monolog].include?(id)

      assert_select "section#investigation[aria-labelledby=investigation-title]" do
        assert_select "h2#investigation-title", "Investigation"
        assert_select "strong", text: "Review needed.", count: review ? 1 : 0
        assert_select "a[href=?]", pr
        assert_select "a[href=?]", "#{pr}/checks?check_run_id=#{check_id}"
        assert_select ".cluster a[href*='/blob/']", minimum: 2 do |sources|
          sources.each { assert_match %r{/blob/[0-9a-f]{40}/.+#L\d+}, it["href"] }
        end
        assert_select "details summary", /Proposed patch for .+ \(#{side}\)/
        assert_select ".patch button", text: "Copy patch", count: 1
        source = css_select(".patch__raw[hidden][data-clipboard-target=source]").sole.text
        assert_equal digest, Digest::SHA256.hexdigest(source), id
        assert_select ".patch__scroll", count: source.scan(/^\+\+\+ b\//).size
        assert_select ".patch__hunk", count: source.scan(/^@@ /).size
        assert_select "code[data-clipboard-target=source]", count: 2 do |blocks|
          assert_equal command, blocks.first.text
          assert_includes blocks.last.text, command
          assert_includes blocks.last.text, "GitHub check #{check_id}"
          assert_includes blocks.last.text, "--run and --execution"
          assert_includes blocks.last.text, "publish nothing"
          if separate_control
            assert_includes blocks.last.text, "Do not execute workflow steps or run Docker"
            refute_match(/--reproduce|--\w+-patch/, blocks.last.text)
          else
            assert_includes blocks.last.text, "--reproduce"
            assert_includes blocks.last.text, "--#{side}-patch"
          end
        end
        if separate_control
          assert_select ".badge--caution", "Separate Docker control"
          assert_select "p", /exited 2 before Docker.*image IDs differed/
          assert_select "details .meta", /The CLI couldn’t reproduce/
          assert_select "details", text: /CLI result|verified_local|reported no differences/, count: 0
        elsif %w[pytest-xdist-nodeid pytest-fixture-registry].include?(id)
          assert_select ".badge--caution", "Installed package changed"
          assert_select "details .meta", /provenance_changed/
        else
          assert_select ".badge", review ? "Review required" : "Verified locally"
          assert_select "details .meta", /#{review ? "review_required" : "verified_local"}/
        end
        assert_select "details code", "COMMITKIN_TOKEN"
        assert_select "a[href=?]", "https://app.commitkin.com/cli"
        assert_select "a[href$='#investigate-a-failed-check']"
      end
    end
  end

  test "the three pytest replays keep both CLI differences despite the independent archive controls" do
    %w[pytest pytest-xdist-nodeid pytest-fixture-registry].each do |id|
      get finding_path(id)
      assert_select "#investigation" do
        assert_select "p", /dependency_fingerprint during both reproduction and patch verification/
        assert_select "p", /separate Docker run.*matched the CI fingerprint/
        assert_select "details .meta", /remain unconfirmed for both CLI runs/
        assert_select "details", text: /reported no differences/, count: 0
        assert_select "details code", /Explain dependency_fingerprint on both CLI runs/
      end
    end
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

  test "Python custom builds distinguish independent controls from CLI verification" do
    get finding_path("cython")
    assert_select "#investigation" do
      assert_select "p", /Only tzconversion failed.*both targets built/
      assert_select "details p", /Version 1\.1\.1 couldn’t build/
      assert_select "p", /APPLY_PANDAS_FIX=1.*inside the unpacked pandas source/
      assert_select "summary", "Proposed patch for the unpacked pandas source (consumer)"
      assert_select "a[href$='test_pandas_build.py#L33-L38']", "Patch location"
      assert_select "p", /wheel and dependency hashes matched CI/
      assert_select ".meta", /pandas-dev\/pandas@1026aa1ba6d0/
      assert_select "a[href=?]", "https://github.com/pandas-dev/pandas/commit/db12163988ce45b88f8a2528491690af6ce55b27"
    end

    get finding_path("pandas-index")
    assert_select "#investigation" do
      assert_select "p", /separate step in the same workflow kept the candidate wheel/
      assert_select "details p", /Version 1\.1\.1 couldn’t build/
      assert_select "p", /restored the CI dependency fingerprint.*image IDs differed.*pandas wheel hashes/
      assert_select "p", text: /only in local Docker/, count: 0
      assert_select ".meta", /demo-skfolio@92bebe84e7b7/
      assert_select "a[href=?]", "https://github.com/skfolio/skfolio/commit/1aa2b483102c69807776b68ba9512d41a6258385"
    end
  end

  test "PHP investigations distinguish historical fixes, fresh artifacts and review limits" do
    I18n.t("findings.cases").select { it[:language] == "PHP" }.each do |finding|
      id = finding.fetch(:id)
      get finding_path(id)
      assert_select "#investigation" do
        assert_select "a[href*='/commit/']", text: "historical fix" do |links|
          assert_match %r{/commit/[0-9a-f]{40}\z}, links.first["href"]
        end
        assert_select "p", /unpatched change failed twice.*historical fix only in local Docker/
        changed = %w[composer guzzle-psr7 phpunit twig].include?(id)
        assert_select "p", text: /different ZIP digest/, count: changed ? 1 : 0
        assert_select "details .meta", text: %r{linux/amd64}, count: %w[doctrine-orm laravel-framework monolog].include?(id) ? 0 : 1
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
      get finding_path(id)
      assert_select "#investigation" do
        assert_select "a", "Commitkin v1.1.1 demo PR"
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
        assert_select "details code", text: /DOCKER_DEFAULT_PLATFORM/, count: rerun ? 1 : 0
        if rerun
          assert_select "p", /by digest.*shared tag unchanged.*under emulation/
          assert_select "p", /--reproduce and --consumer-patch matched the CI diagnostics and reported no differences/
          prompt = css_select("code[data-clipboard-target=source]").last.text
          assert_includes prompt, "golang@sha256:d4287285014a0f2664e06158c254c19ac707abbdc2120e66cf6a5b6b6d29ed8f"
          assert_includes prompt, "DOCKER_DEFAULT_PLATFORM=linux/amd64"
          assert_includes prompt, "This selects the platform only"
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

  test "unknown findings are not public pages" do
    get finding_path("unknown")
    assert_response :not_found
    get "/findings/puma/extra"
    assert_response :not_found
  end
end
