require "application_system_test_case"

class PublicPagesTest < ApplicationSystemTestCase
  # System tests share one browser session, so set the phone viewport for each test.
  setup { page.current_window.resize_to(390, 844) }

  test "a mobile visitor reaches the CLI and sign-in without horizontal scrolling" do
    digest = "a" * 64
    RunnerRelease.stub(:digests, { "linux-amd64" => digest }) do
      visit root_path
      assert_selector "h1", text: "Your tests pass. What about theirs?"
      assert_no_horizontal_overflow

      click_link I18n.t("home.show.setup")
      assert_current_path new_session_path
      assert_button I18n.t("sessions.new.button")
      assert_no_horizontal_overflow

      visit root_path
      click_link I18n.t("home.show.cli_guide")
      assert_current_path %r{/cli#agent-setup\z}, url: true
      assert_selector "#agent-setup h1", text: I18n.t("cli.show.title")
      assert_selector ".cli-topics a[aria-current=location]", text: I18n.t("cli.show.topics.setup")
      assert_no_selector "#install-skills"
      click_link I18n.t("cli.show.topics.agents")
      assert_selector "#install-skills:target"
      %w[codex claude cursor].each do |agent|
        assert_keyboard_copy I18n.t("cli.agents.copy", agent: I18n.t("cli.agents.#{agent}"))
      end
      assert_keyboard_copy I18n.t("application.agent_prompt.check.copy")
      assert_keyboard_copy I18n.t("application.agent_prompt.investigate.copy")
      assert_not AnalyticsCounter.exists?(metric: "connect_clicked")
      assert_no_selector "#cli-download"
      click_link I18n.t("cli.show.topics.setup"), exact: true
      assert_link I18n.t("cli.platform.download"), href: runner_binary_path(digest:, platform: "linux-amd64")
      find(".cli-platforms summary").click
      assert_selector "code.sha", text: digest
      assert_selector "code", text: "commitkin login"
      assert_no_horizontal_overflow

      click_link I18n.t("cli.setup.enter")
      assert_current_path new_session_path
      assert_selector "h1", text: I18n.t("sessions.new.heading")
      assert_button I18n.t("sessions.new.button")
      assert_equal 1, AnalyticsCounter.where(metric: "homepage_cli_clicked").sum(:total)
      assert_equal 1, AnalyticsCounter.where(metric: "cli_viewed").sum(:total)
      assert_equal 1, AnalyticsCounter.where(metric: "cli_sign_in_clicked").sum(:total)
    end
  end

  test "the local migration preview explains consent before running an agent" do
    visit root_path
    click_link I18n.t("home.show.migrate")
    assert_current_path %r{/cli#migrate\z}, url: true
    assert_selector "#migrate", text: I18n.t("cli.migrations.heading")
    assert_no_selector "#cli-download"
    assert_selector ".cli-topics a[aria-current=location]", text: I18n.t("cli.show.topics.migrations")
    assert_text I18n.t("cli.migrations.guides.permission")
    %w[npm python php go rust ruby].each do |ecosystem|
      summary = find(".cli-ecosystems summary", text: I18n.t("cli.migrations.#{ecosystem}.heading"))
      summary.send_keys(:enter)
      assert_keyboard_copy I18n.t("cli.migrations.#{ecosystem}.copy")
      summary.click
    end
    assert_no_horizontal_overflow

    visit findings_path
    click_link I18n.t("findings.index.migration.guide")
    assert_current_path %r{/cli#migrate\z}, url: true
    assert_selector "#migrate", text: I18n.t("cli.migrations.heading")
  end

  test "visitors can reach release checks and guide comparisons without signing in" do
    visit root_path
    click_link I18n.t("home.release.guide")
    assert_current_path %r{/cli#release\z}, url: true
    assert_text I18n.t("cli.migrations.release.constraints")
    click_link I18n.t("cli.migrations.guides.heading")
    assert_selector "#guides:target"
    assert_text I18n.t("cli.migrations.guides.results")
    assert_no_horizontal_overflow
  end

  test "the homepage links directly to skill installation" do
    visit root_path
    click_link I18n.t("shared.install_agent_skill")
    assert_current_path %r{/cli#install-skills\z}, url: true
    assert_selector "#install-skills", text: I18n.t("shared.install_agent_skill")
    assert_not AnalyticsCounter.exists?(metric: "connect_clicked")
  end

  test "a mobile visitor can read the Cobra case from the homepage and Findings, then start setup" do
    visit root_path
    click_link I18n.t("home.show.example")
    assert_current_path cobra_boa_path
    assert_selector "h1", text: I18n.t("findings.cobra_boa.title")
    assert_no_horizontal_overflow
    click_link I18n.t("findings.show.back")
    assert_current_path findings_path
    assert_no_horizontal_overflow
    click_link I18n.t("application.cobra_feature.read")
    assert_current_path cobra_boa_path
    click_link I18n.t("findings.show.connect")
    assert_current_path new_session_path
    assert_equal 1, AnalyticsCounter.where(metric: "homepage_example_clicked").sum(:total)
    assert_equal 1, AnalyticsCounter.where(metric: "findings_index_detail_clicked").sum(:total)
    assert_equal 2, AnalyticsCounter.where(metric: "finding_viewed").sum(:total)
    page.document.synchronize(errors: [ ActiveRecord::RecordNotFound ]) do
      assert_equal 1, AnalyticsCounter.find_sole_by(metric: "finding_connect_clicked").total
    end
  end

  test "MCP has a separate setup page, copyable prompts and its own active navigation" do
    visit root_path
    click_link I18n.t("home.show.mcp.connect")
    assert_current_path mcp_guide_path
    assert_no_horizontal_overflow
    find("button[aria-controls=site-menu]").click
    assert_selector "#site-menu a[aria-current=page]", text: "MCP", count: 1
    assert_no_selector "#site-menu a[aria-current=page]", text: "CLI"
    find("button[aria-controls=site-menu]").click
    %w[public connected].each do |access|
      within("section##{access}") do
        assert_keyboard_copy I18n.t("mcp_guide.show.#{access}.copy")
        %w[codex claude].each do |client|
          find("summary", text: I18n.t("mcp_guide.show.#{client}")).send_keys(:enter)
          assert_keyboard_copy I18n.t("mcp_guide.show.#{access}.#{client}")
          assert_no_horizontal_overflow
        end
      end
    end
    assert_keyboard_copy I18n.t("application.agent_prompt.finding.copy")
    assert_keyboard_copy I18n.t("application.agent_prompt.pull_request.copy")
    click_link I18n.t("mcp_guide.show.public.example")
    assert_current_path finding_path("chrono")
  end

  test "a mobile visitor can copy prompts and commands and open the worked example" do
    visit root_path
    within("section[aria-labelledby=local]") do
      assert_no_selector ".agent-workflow"
      find("summary").send_keys(:enter)
      assert_selector ".agent-workflow"
      assert_no_horizontal_overflow
      %w[discover check investigate reproduce].each do |task|
        assert_keyboard_copy I18n.t("application.agent_prompt.#{task}.copy")
        assert_keyboard_copy I18n.t("home.show.local.#{task}.copy")
      end
    end
    within("section[aria-labelledby=investigate]") do
      click_link I18n.t("home.show.investigation.evidence")
    end
    assert_current_path %r{/findings/websocket-driver-actioncable#investigation\z}, url: true
    assert_selector "#investigation .badge", text: "Verified locally"
  end

  test "wrapped CLI commands stay clear of their copy buttons" do
    page.current_window.resize_to(500, 844)
    visit cli_path(anchor: "investigate")
    find("section[aria-labelledby=investigate] summary").click
    assert_selector "section[aria-labelledby=investigate] .code-block"
    overlaps = page.evaluate_script(<<~JS)
      document.fonts.ready.then(() => Array.from(document.querySelectorAll(".code-block")).filter(block => {
        const button = block.querySelector("button").getBoundingClientRect()
        const range = document.createRange()
        range.selectNodeContents(block.querySelector("code"))
        return Array.from(range.getClientRects()).some(line =>
          line.right > button.left && line.top < button.bottom && line.bottom > button.top
        )
      }).map(block => block.querySelector("button").getAttribute("aria-label")))
    JS
    assert_empty overlaps
  end

  test "a mobile visitor can jump to the CLI examples and copy a patch command" do
    visit cli_path
    click_link I18n.t("cli.show.topics.checks")
    assert_selector "#consumers:target"
    assert_keyboard_copy I18n.t("cli.checks.discovery.copy")
    assert_keyboard_copy I18n.t("cli.checks.discovery.human")
    assert_keyboard_copy I18n.t("cli.checks.discovery.consumer")

    click_link I18n.t("cli.checks.usage.heading")
    assert_selector "#cli-usage:target"
    assert_keyboard_copy I18n.t("cli.checks.usage.check")
    assert_keyboard_copy I18n.t("cli.checks.usage.human")

    click_link I18n.t("cli.show.topics.investigate")
    assert_selector "#investigate:target"
    within("section[aria-labelledby=investigate]") do
      find("summary").click
      assert_keyboard_copy I18n.t("cli.investigate.diff")
      assert_keyboard_copy I18n.t("cli.investigate.consumer")
    end
    assert_no_horizontal_overflow
  end

  test "a mobile visitor can open the Ruby finding from the homepage examples" do
    visit root_path
    within ".compatibility-home__examples" do
      find("a[aria-label='View finding for RubyGems']").click
    end
    assert_current_path finding_path("puma")
    assert_selector "article h1", text: "Puma’s shutdown change leaves Solid Queue running"
  end

  test "a mobile visitor can follow an investigation link from the findings index" do
    visit findings_path
    within("#minitest") { click_link "Investigation" }
    assert_current_path %r{/findings/minitest#investigation\z}, url: true
    assert_selector "#investigation .badge", text: "Review required"
  end

  test "a mobile visitor can open the findings and read a replay" do
    visit root_path
    find("button[aria-controls=site-menu]").click
    within("#site-menu") { click_link I18n.t("navigation.findings") }
    assert_current_path findings_path
    assert_no_horizontal_overflow
    find("main header summary").click
    assert_text I18n.t("findings.index.controls")
    within("#puma") { click_link "Puma’s shutdown change leaves Solid Queue running" }
    assert_current_path finding_path("puma")
    assert_selector "article h1", text: "Puma’s shutdown change leaves Solid Queue running"
    assert_no_horizontal_overflow
    click_link "Frozen Action View prefixes break view setup in rspec-rails"
    assert_current_path finding_path("actionview-rspec-rails")
    assert_selector "pre", text: "FrozenError: can't modify frozen Array"
    assert_no_horizontal_overflow
    click_link "Active Record’s new keyword argument breaks Heya’s scheduler queries"
    assert_current_path finding_path("activerecord-heya")
    assert_selector "pre", text: "ArgumentError: wrong number of arguments (given 1, expected 0)"
    assert_no_horizontal_overflow
    click_link "All findings"
    assert_current_path findings_path
    within("#confighttp") { click_link "OpenTelemetry’s HTTP decoder makes OTelDB ignore its remote-write time limit" }
    assert_current_path finding_path("confighttp")
    assert_selector "pre", text: "expected: 100000h0m0s actual  : 24h0m0s"
    assert_selector "h2", text: "Related findings"
    assert_no_horizontal_overflow
    click_link href: finding_path("banbot")
    assert_current_path finding_path("banbot")
    assert_selector "pre", text: "adv/main.go:10:8: undefined: entry.AddCmdJob"
    assert_text "TestMainBlankImportRegistersFundingRateSource"
    assert_link href: finding_path("chalkos")
    assert_no_horizontal_overflow
    click_link "Adding Query to chi’s Router interface breaks Adele Framework’s mux build"
    assert_current_path finding_path("chi")
    assert_selector "pre", text: "*Mux does not implement chi.Router (missing method Query)"
    assert_link href: finding_path("chalkos")
    assert_link href: finding_path("banbot")
    assert_no_horizontal_overflow
    click_link "All findings"
    within("#client-golang") { click_link "An extra Prometheus query result stops OpenChoreo’s metrics adapter from compiling" }
    assert_current_path finding_path("client-golang")
    assert_selector "pre", text: "assignment mismatch: 3 variables but c.api.QueryRange returns 4 values"
    assert_link href: finding_path("banbot")
    assert_no_horizontal_overflow
    click_link href: finding_path("chalkos")
    assert_current_path finding_path("chalkos")
    assert_selector "pre", text: "pkg/registry/osimage_test.go:66:92: cannot use img"
    assert_link href: finding_path("banbot")
    assert_link href: finding_path("chi")
    assert_no_horizontal_overflow
    click_link "All findings"
    within("#inference-gateway-sdk") { click_link "Nullable stream fields in the Inference Gateway SDK break the ADK server build" }
    assert_current_path finding_path("inference-gateway-sdk")
    assert_selector "pre", text: "mismatched types *string and untyped string"
    assert_link href: finding_path("banbot")
    assert_link href: finding_path("chalkos")
    assert_no_horizontal_overflow
    click_link "All findings"
    within("#parse") { click_link "Adding Match to parse’s Parser interface breaks templ’s JavaScript tokenizer build" }
    assert_current_path finding_path("parse")
    assert_selector "pre", text: "utf8RuneParser does not implement parse.Parser[string] (missing method Match)"
    assert_link href: finding_path("banbot")
    assert_link href: finding_path("chalkos")
    assert_no_horizontal_overflow
    click_link "All findings"
    within("#pflag") { click_link "A pflag help change crashes Open Component Model’s documentation generator" }
    assert_current_path finding_path("pflag")
    assert_selector "pre", text: "panic: runtime error: invalid memory address or nil pointer dereference"
    assert_link href: finding_path("banbot")
    assert_link href: finding_path("chalkos")
    assert_no_horizontal_overflow
  end

  test "a mobile visitor can inspect a proposal and copy its command and agent prompt by keyboard" do
    visit finding_path("minitest", anchor: "investigation")
    within("#investigation") do
      assert_text "Review required"
      patch, instructions = all("summary", count: 2)
      patch.send_keys(:enter)
      assert_selector ".patch__path", count: 6
      assert_selector ".patch__path", text: "test/unit/transloadit/test_transport_compatibility.rb"
      assert_no_horizontal_overflow
      page.execute_script("navigator.clipboard.writeText = async text => { window.copiedPatch = text }")
      find_button("Copy patch").send_keys(:enter)
      assert_selector ".patch [aria-live=polite]", text: I18n.t("shared.copied")
      assert_equal Rails.root.join("config/findings/minitest.patch").read, page.evaluate_script("window.copiedPatch")
      page.execute_script("delete navigator.clipboard.writeText")
      patch.send_keys(:space)
      assert_no_selector ".patch"
      instructions.send_keys(:enter)
      assert_text "commitkin login"
      assert_no_horizontal_overflow
      assert_keyboard_copy I18n.t("shared.copy_investigation")
      assert_keyboard_copy I18n.t("shared.copy_prompt")
    end
  end

  test "a mobile visitor can inspect the PHP replay and copy the pinned commands and prompt" do
    visit finding_path("doctrine-orm", anchor: "investigation")
    within("#investigation") do
      assert_text "Verified locally"
      evidence, patch, instructions = all("summary", count: 3)
      evidence.send_keys(:enter)
      assert_text "SHA-256 fingerprints"
      assert_text "unsupported_workflow"
      assert_no_horizontal_overflow
      evidence.send_keys(:space)
      patch.send_keys(:enter)
      assert_selector ".patch__path", text: "RegisterDoctrineListenerPass.php"
      assert_no_horizontal_overflow
      patch.send_keys(:space)
      instructions.send_keys(:enter)
      assert_text "Use the current Commitkin CLI"
      assert_no_horizontal_overflow
      [ "Copy replay command", "Copy patch command", "Copy agent prompt" ].each do |label|
        button = find("button[aria-label='#{label}']")
        button.send_keys(:enter)
        assert_selector ".code-block:has(button[aria-label='#{label}']) [aria-live=polite]", text: I18n.t("shared.copied"), visible: :all
      end
    end
  end

  test "a mobile visitor can inspect both Cython targets and copy the release replay prompt" do
    visit finding_path("cython", anchor: "investigation")
    within("#investigation") do
      assert_text "Review required"
      evidence, patch, harness, instructions = all("summary", count: 4)
      evidence.send_keys(:enter)
      assert_text "SHA-256 fingerprints"
      assert_no_horizontal_overflow
      evidence.send_keys(:space)
      patch.send_keys(:enter)
      assert_text "pandas-dev/pandas@1026aa1ba6d0"
      assert_selector ".patch__path", count: 2
      assert_no_horizontal_overflow
      patch.send_keys(:space)
      harness.send_keys(:enter)
      assert_text "demo-pandas-cython-build@c14920e63d57"
      assert_selector ".patch__path", text: "test_pandas_build.py"
      assert_no_horizontal_overflow
      harness.send_keys(:space)
      instructions.send_keys(:enter)
      assert_text "Use the current Commitkin CLI"
      page.execute_script("navigator.clipboard.writeText = async text => { window.copiedPrompt = text }")
      find("button[aria-label='Copy agent prompt']").send_keys(:enter)
      assert_selector "[aria-live=polite]", text: I18n.t("shared.copied"), visible: :all
      prompt = page.evaluate_script("window.copiedPrompt")
      page.execute_script("delete navigator.clipboard.writeText")
      assert_includes prompt, "GitHub check 152947801022"
      assert_includes prompt, "--execution"
      assert_not_includes prompt, "APPLY_PANDAS_FIX"
      assert_not_includes prompt, "--consumer-patch"
      assert_no_horizontal_overflow
    end
  end

  test "the mobile patch scrolls independently and clipboard denial selects the original diff" do
    visit finding_path("ruby-llm", anchor: "investigation")
    find("summary", text: "Proposed patch").click
    within(".patch") do
      assert_selector ".patch__addition", count: 7
      assert_selector ".patch__added", text: "+7"
      assert_no_horizontal_overflow
      assert page.evaluate_script("document.querySelector('.patch__scroll').scrollWidth > document.querySelector('.patch__scroll').clientWidth")
      page.execute_script(<<~JS)
        navigator.clipboard.writeText = async () => {
          delete navigator.clipboard.writeText
          throw new DOMException("Clipboard denied", "NotAllowedError")
        }
      JS
      click_button "Copy patch"
      assert_text I18n.t("shared.copy_manually")
      assert_no_selector "table"
      assert_equal Rails.root.join("config/findings/ruby-llm.patch").read, page.evaluate_script("window.getSelection().toString()")
      assert_no_horizontal_overflow
      click_button "Copy patch"
      assert_selector "table"
      assert_no_selector ".patch__raw"
      assert_text I18n.t("shared.copied")
    end
  end

  test "manual copy preserves the full patch and leaves partial selections to the browser" do
    visit finding_path("ruby-llm", anchor: "investigation")
    find("summary", text: "Proposed patch").click
    page.execute_script("Object.defineProperty(navigator, 'clipboard', { value: undefined, configurable: true })")
    click_button "Copy patch"
    assert_text I18n.t("shared.copy_manually")

    full, partial = page.evaluate_script(<<~JS)
      (() => {
        const patch = document.querySelector(".patch__raw")
        function copy() {
          const event = new ClipboardEvent("copy", { cancelable: true, bubbles: true, clipboardData: new DataTransfer() })
          patch.dispatchEvent(event)
          return [event.defaultPrevented, event.clipboardData.getData("text/plain")]
        }
        const full = copy()
        window.getSelection().getRangeAt(0).setEnd(patch.firstChild, patch.textContent.length - 1)
        return [full, copy()]
      })()
    JS
    assert_equal [ true, Rails.root.join("config/findings/ruby-llm.patch").read ], full
    assert_equal [ false, "" ], partial
    assert_text I18n.t("shared.copy_manually")
  ensure
    page.execute_script("delete navigator.clipboard")
  end

  test "a denied clipboard write selects the command for manual copying" do
    visit finding_path("rdoc", anchor: "investigation")
    within("#investigation") do
      find("summary", text: "Investigate with your coding agent").click
      page.execute_script(<<~JS)
        navigator.clipboard.writeText = async () => {
          delete navigator.clipboard.writeText
          throw new DOMException("Clipboard denied", "NotAllowedError")
        }
      JS
      button = find("button[aria-label='Copy investigation command']")
      button.click
      assert_text I18n.t("shared.copy_manually")
      assert_equal "commitkin investigate --pr https://github.com/commitkin/demo-rdoc/pull/2",
        page.evaluate_script("window.getSelection().toString()")
      button.click
      assert_selector "[aria-live=polite]", text: I18n.t("shared.copied"), visible: :all
      assert_no_text I18n.t("shared.copy_manually")
    end
  end

  test "mobile visitors can read the Plurimath argument error and follow related Ruby findings" do
    open_bookmarked_finding "umath"
    assert_selector "pre", text: "wrong number of arguments (given 5, expected 3)"
    assert_text "RawParser.ruby_result"
    assert_link href: finding_path("actionview-rspec-rails")
    assert_link href: finding_path("activerecord-heya")
    assert_no_horizontal_overflow
  end

  test "a mobile visitor can read the Action Cable socket assertion from a bookmarked finding" do
    open_bookmarked_finding "websocket-driver-actioncable"
    assert_selector "pre", text: "Expected process! to be called 1 times, but was called 0 times."
    assert_link href: finding_path("actionview-rspec-rails")
    assert_link href: finding_path("activerecord-heya")
    assert_no_horizontal_overflow
  end

  test "mobile visitors can read the Datadog, Flow and Agio compiler diagnostics" do
    open_bookmarked_finding "datadog-api-client-go"
    assert_selector "pre", text: "NullableString"
    assert_selector "pre", text: "NullableInt64"
    assert_selector ".finding__comparison", text: "316 passes"
    assert_text "350 passing events, including 34 parent results"
    assert_no_horizontal_overflow

    open_bookmarked_finding "flow-vault"
    assert_selector "pre", text: "wrong type for method Metadata"
    assert_text "TestVaultFromName_EmptyAndDemo"
    assert_no_horizontal_overflow

    open_bookmarked_finding "nsgo"
    assert_selector "pre", text: "chatview/quota.go:273:126"
    assert_text "TestSidebarShowsTheAccountsLimits"
    assert_link href: finding_path("banbot")
    assert_link href: finding_path("chalkos")
    assert_no_horizontal_overflow
  end

  test "mobile visitors can read the pinned dependency and missing import diagnostics" do
    visit findings_path
    click_link "Go (20)"
    assert_selector "#language-go:target"
    click_link href: finding_path("agentfox-workspace-api")
    assert_current_path finding_path("agentfox-workspace-api")
    assert_selector "pre", text: "dirty.go:247:12: undefined: tools.Workspace"
    assert_no_horizontal_overflow

    open_bookmarked_finding "go-fabric"
    assert_selector "pre", text: "go-fabric/controller/thread: import lookup disabled by -mod=readonly"
    assert_no_horizontal_overflow
  end

  test "mobile visitors can read the Goose parser error and the local control" do
    open_bookmarked_finding "interpolate"
    assert_selector "pre", text: "internal/sqlparser/parser.go:204:34: undefined: interpolate.Interpolate"
    assert_text "go test -run '^TestEnvsub$' ./internal/sqlparser"
    assert_text "interpolate.Expand(line, &envWrapper{})"
    assert_no_horizontal_overflow
  end

  test "mobile visitors can read the Domonda multipart compiler failure and related Go findings" do
    open_bookmarked_finding "go-fs"
    assert_selector "h1", text: "A go-fs multipart change stops Domonda go-htmlform’s upload test from compiling"
    assert_selector "pre", text: "undefined: multipartfs.FromRequestForm"
    assert_text "TestHandler_POST"
    assert_text "The same candidate ZIP passed locally after we changed only the handler to call multipartfs.NewFromRequest and fs.Register."
    assert_link href: finding_path("banbot")
    assert_link href: finding_path("chalkos")
    assert_link href: "https://github.com/commitkin/demo-go-fs-multipart/pull/1"
    assert_no_horizontal_overflow
  end

  test "mobile visitors can read the Go compiler diagnostics and follow related replays" do
    open_bookmarked_finding "go-gh"
    assert_selector "pre", text: "ghMarkdown.WithoutIndentation()"
    assert_text "TestPRView_Preview"
    assert_link href: finding_path("banbot")
    assert_link href: finding_path("chalkos")
    assert_no_horizontal_overflow

    open_bookmarked_finding "go-unifi"
    assert_selector "pre", text: "undefined: settings.SettingIpsSuppression"
    assert_text "TestIpsSuppressionAlertsRoundTrip"
    assert_link href: finding_path("chalkos")
    assert_no_horizontal_overflow
    click_link href: finding_path("banbot")
    assert_current_path finding_path("banbot")
  end

  test "a mobile visitor can read both Cloud Tasks registration errors from a bookmarked finding" do
    open_bookmarked_finding "google-cloudtasks"
    assert_selector "pre", text: "cmd/emulator/main.go:149:45"
    assert_selector "pre", text: "emulator/emulator.go:135:39"
    assert_selector "pre", text: "missing method BatchCreateTasks"
    assert_link href: finding_path("banbot")
    assert_link href: finding_path("chalkos")
    assert_no_horizontal_overflow
  end

  test "mobile visitors can inspect a prebuilt npm patch and copy the pinned investigation" do
    visit finding_path("dayjs", anchor: "investigation")
    within("#investigation") do
      patch, instructions = all("summary", count: 2)
      patch.send_keys(:enter)
      assert_selector ".patch__path", text: "plugin/timezone.js"
      assert_selector ".patch__path", text: "src/plugin/timezone/index.js"
      assert_selector ".patch__marker", text: "No newline at end of file", count: 2
      assert_no_horizontal_overflow
      patch.send_keys(:space)
      instructions.send_keys(:enter)
      assert_no_horizontal_overflow
      page.execute_script("navigator.clipboard.writeText = async text => { window.copied = text }")
      find("button[aria-label='Copy agent prompt']").send_keys(:enter)
      prompt = page.evaluate_script("window.copied")
      assert_includes prompt, "GitHub check 153394319779"
      assert_includes prompt, "--execution 01a27eb0-9459-7f6e-83fa-30fccb59bcfb"
      assert_not_includes prompt, "--producer-patch"
    ensure
      page.execute_script("delete navigator.clipboard.writeText")
    end
  end

  test "mobile visitors can inspect the diagnostic libc control and copy its pinned prompt" do
    visit finding_path("rust-libc", anchor: "investigation")
    within("#investigation") do
      assert_text "compile-only diagnostic"
      evidence, patch, instructions = all("summary", count: 3)
      evidence.send_keys(:enter)
      assert_text "unsupported_workflow"
      assert_text "SHA-256 fingerprints"
      assert_no_horizontal_overflow
      evidence.send_keys(:space)
      assert_text "Diagnostic patch for libc"
      patch.send_keys(:enter)
      assert_selector ".patch__path", text: "src/unix/bsd/apple/mod.rs"
      assert_no_horizontal_overflow
      patch.send_keys(:space)
      instructions.send_keys(:enter)
      assert_no_horizontal_overflow
      page.execute_script("navigator.clipboard.writeText = async text => { window.copied = text }")
      find("button[aria-label='Copy agent prompt']").send_keys(:enter)
      prompt = page.evaluate_script("window.copied")
      assert_includes prompt, "GitHub check 153483944826"
      assert_includes prompt, "--execution 01a27f2e-3ebb-7cd8-897a-2448fcb0654e"
      assert_not_includes prompt, "Prefer the nix fix"
      assert_not_includes prompt, "--build-image 5805b55979fc5d8130c4388710c33801a769e5a9 --producer-patch rust-libc.patch"
      assert_includes prompt, "Don’t run repository code"
    ensure
      page.execute_script("delete navigator.clipboard.writeText")
    end
  end

  test "mobile visitors can copy the Go investigation matching the new check by keyboard" do
    visit finding_path("inference-gateway-sdk", anchor: "investigation")
    within("#investigation") do
      patch, instructions = all("summary", count: 2)
      patch.send_keys(:enter)
      assert_selector ".patch__path", text: "server/agent_streamable.go"
      assert_no_horizontal_overflow
      patch.send_keys(:space)
      instructions.send_keys(:enter)
      assert_text "commitkin login"
      assert_no_horizontal_overflow

      check = find("a[href*='/checks?check_run_id=']")[:href]
      pr, check_id = check.split("/checks?check_run_id=")
      command = "commitkin investigate --pr #{pr}"
      page.execute_script("navigator.clipboard.writeText = async text => { window.copied = text }")
      find("button[aria-label='Copy investigation command']").send_keys(:enter)
      assert_equal command, page.evaluate_script("window.copied")
      find("button[aria-label='Copy agent prompt']").send_keys(:enter)
      prompt = page.evaluate_script("window.copied")
      assert_includes prompt, command
      assert_includes prompt, "GitHub check #{check_id}"
      assert_not_includes prompt, "fixture"
    ensure
      page.execute_script("delete navigator.clipboard.writeText")
    end
  end

  test "a mobile visitor can read the S3 test error from the Fluentd bookmark" do
    open_bookmarked_finding "fluentd"
    assert_selector "pre", text: "NameError: uninitialized constant S3InputTest::Yajl"
    assert_link href: finding_path("actionview-rspec-rails")
    assert_link href: finding_path("activerecord-heya")
    assert_no_horizontal_overflow
  end

  test "a mobile visitor can read the WebMock failure from a bookmarked finding" do
    open_bookmarked_finding "protocol-http1"
    assert_selector "pre", text: "uninitialized constant Protocol::HTTP1::Reason"
    assert_link href: finding_path("actionview-rspec-rails")
    assert_link href: finding_path("activerecord-heya")
    assert_no_horizontal_overflow
  end

  test "a mobile visitor can open the Lezer bookmark and read the Parcel failure" do
    open_bookmarked_finding "lezer-lr"
    assert_selector "pre", text: "Error: Undefined dialect json specified"
    assert_link href: finding_path("pierre-highlights")
    assert_link href: finding_path("dayjs")
    assert_no_horizontal_overflow
  end

  test "a mobile visitor can follow the Day.js bookmark to the MUI X failure" do
    open_bookmarked_finding "dayjs"
    assert_selector "pre", text: "AssertionError: expected 1 to equal 31"
    assert_link href: finding_path("pierre-highlights")
    assert_link href: finding_path("jsdom")
    assert_no_horizontal_overflow
  end

  test "visitors can jump to a language and read the full-width findings on desktop and mobile" do
    page.current_window.resize_to(1280, 900)
    visit findings_path
    assert_operator find("#language-python").rect.y, :>, find("#language-javascript").rect.y
    package = find(".findings__package", text: "@pierre/highlights")
    assert_operator package.find("ul").rect.width, :>, package.rect.width / 2
    assert_operator package.find("ul").rect.x, :>, package.find("h3").rect.x
    assert_no_horizontal_overflow

    page.current_window.resize_to(640, 844)
    assert_in_delta find("h3", text: "jsdom").rect.height, package.find("h3").rect.height, 0.01
    assert_no_horizontal_overflow

    page.current_window.resize_to(390, 844)
    name = package.find("h3").rect
    assert_operator package.find("ul").rect.y, :>=, name.y + name.height
    assert_no_horizontal_overflow
    click_link href: "#language-javascript"
    assert_selector "h2:target", text: "JavaScript"
    within("#jsdom") { click_link href: finding_path("jsdom") }
    assert_current_path finding_path("jsdom")
    assert_selector "pre", text: "row-delete"
    assert_selector "pre", text: "files-more-new-file"
    assert_no_horizontal_overflow
    click_link href: finding_path("jsdom-socialreins")
    assert_selector ".finding__output", text: "actually been called 1 times"
    assert_link href: finding_path("jsdom")
    assert_no_horizontal_overflow
  end

  test "a mobile visitor can follow the Click findings from Kedro to Typer" do
    open_bookmarked_finding "click-kedro"
    assert_selector "pre", text: "NoneType: None"
    assert_text "hint to look for pyproject.toml"
    assert_text "both tests passed on 8.5.0 and failed on 8.5.1"
    assert_no_horizontal_overflow
    click_link href: finding_path("click-typer")
    assert_current_path finding_path("click-typer")
    assert_selector ".finding__output", text: 'assert result.output.count("Usage") == 1'
    assert_text "regression test added later in Typer #1278"
    assert_text "kept Click’s exit status of 2"
    assert_link href: finding_path("click-kedro")
    assert_no_horizontal_overflow
  end

  test "a mobile visitor can open the Pydantic AI replay from the Docutils bookmark" do
    open_bookmarked_finding "docutils"
    assert_selector "pre", text: "KeyError: 'language'"
    assert_no_horizontal_overflow
    click_link href: finding_path("anthropic-pydantic-ai")
    assert_current_path finding_path("anthropic-pydantic-ai")
    assert_selector ".finding__output", text: "BetaMessageParam(role='user', content=user_content_params)"
    assert_selector ".finding__output", text: "TypeError: 'typing.Union' object is not callable"
    assert_selector ".finding__comparison", text: "Using dictionaries for both messages passed locally"
    assert_link href: finding_path("click-kedro")
    assert_link href: finding_path("click-typer")
    assert_no_horizontal_overflow
  end

  test "mobile visitors can read Airflow’s extra pod fields and follow a related Python finding" do
    open_bookmarked_finding "kubernetes-airflow"
    assert_selector ".finding__output", text: "{'api_version': None, 'kind': None, 'status': None}"
    assert_selector ".finding__comparison", text: "Giving the registered serializer priority made the test pass locally"
    assert_no_horizontal_overflow
    click_link href: finding_path("anthropic-pydantic-ai")
    assert_current_path finding_path("anthropic-pydantic-ai")
  end

  test "mobile visitors can find the missing FastAPI log and follow a related Python finding" do
    visit findings_path
    click_link href: "#language-python"
    assert_selector "h2:target", text: "Python"
    within("#opentelemetry-api-fastapi") { click_link href: finding_path("opentelemetry-api-fastapi") }
    assert_current_path finding_path("opentelemetry-api-fastapi")
    assert_selector ".finding__output", text: "ValueError: not enough values to unpack (expected 1, got 0)"
    assert_no_horizontal_overflow
    click_link href: finding_path("click-kedro")
    assert_current_path finding_path("click-kedro")
  end

  test "mobile visitors can read the retained mxdev pin and follow related Python findings" do
    open_bookmarked_finding "packaging"
    assert_selector "pre", text: "At index 0 diff: 'my.package==1.0.0\\n' != '# my.package==1.0.0 -> mxdev disabled (source)\\n'"
    assert_no_horizontal_overflow
    click_link href: finding_path("packaging-markers")
    assert_current_path finding_path("packaging-markers")
    assert_selector "pre", text: "{'pandas': '0.25.0'}"
    assert_link href: finding_path("packaging")
    assert_no_horizontal_overflow
    click_link href: finding_path("anthropic-pydantic-ai")
    assert_current_path finding_path("anthropic-pydantic-ai")
    assert_link href: finding_path("click-typer")
  end

  test "mobile visitors can read JHipster’s lint warnings and follow the related Day.js finding" do
    visit findings_path(anchor: "typescript-eslint")
    assert_no_horizontal_overflow
    find("li:target > a").click
    assert_current_path finding_path("typescript-eslint")
    assert_selector "pre", text: "unused-imports/no-unused-vars"
    assert_selector "pre", text: "8 problems (0 errors, 8 warnings)"
    assert_no_horizontal_overflow
    click_link href: finding_path("dayjs")
    assert_current_path finding_path("dayjs")
    assert_link href: finding_path("jsdom")
  end

  test "mobile visitors can read the Markdown label mismatch from the Highlights bookmark" do
    open_bookmarked_finding "pierre-highlights"
    assert_selector "pre", text: "Array(344)"
    assert_selector "pre", text: "highlight.test.ts:41:45"
    assert_no_horizontal_overflow
    click_link href: finding_path("jsdom")
    assert_current_path finding_path("jsdom")
    assert_link href: finding_path("pierre-highlights")
    assert_no_horizontal_overflow
  end

  test "mobile visitors can read both FieldArray errors and follow a related JavaScript finding" do
    open_bookmarked_finding "react-hook-form"
    assert_selector "pre", text: "useRhfImageFieldAdapter.ts(28,4): error TS2749"
    assert_selector "pre", text: "useRhfImageFieldAdapter.ts(29,19): error TS2749"
    assert_no_horizontal_overflow
    assert_link href: finding_path("pierre-highlights")
    click_link href: finding_path("dayjs")
    assert_current_path finding_path("dayjs")
    assert_link href: finding_path("jsdom")
  end

  test "mobile visitors can find all four findings under pytest" do
    visit findings_path(anchor: "pytest-xdist-nodeid")
    within("section div", text: "pytest-xdist") do
      assert_selector "h3", exact_text: "pytest"
      assert_link href: finding_path("pytest")
      assert_link href: finding_path("pytest-fixture-registry")
      assert_link href: finding_path("pytest-cheme")
      find("li:target > a").click
    end
    assert_current_path finding_path("pytest-xdist-nodeid")
    assert_selector "pre", text: "[gw1] [ 10%] PASSED test_a.py::TestA::test[1]"
    assert_no_horizontal_overflow
    click_link href: finding_path("pytest")
    assert_current_path finding_path("pytest")
    assert_link href: finding_path("pytest-xdist-nodeid")
    assert_no_horizontal_overflow
    click_link href: finding_path("pytest-fixture-registry")
    assert_current_path finding_path("pytest-fixture-registry")
    assert_selector "pre", text: "AttributeError: 'FixtureManager' object has no attribute '_arg2fixturedefs'"
    assert_text "On pytest 9.2.0, the patched plugin printed both paths but the original test still expected line 5."
    assert_link href: finding_path("pytest")
    assert_link href: finding_path("pytest-xdist-nodeid")
    assert_no_horizontal_overflow
  end

  test "mobile investigation links keep their status and open the correct patch" do
    {
      "jsdom-socialreins" => [ "Verified locally", "vi.stubGlobal" ],
      "numpy-sklearn" => [ "Verified locally", "X.flags.fnc" ],
      "openai-agents" => [ "Verified locally", "field(default_factory=_make_input_tokens_details)" ],
      "pandas-xarray" => [ "Verified locally", "values.astype(object)" ],
      "pillow-skimage" => [ "Verified locally", "image.has_transparency_data" ],
      "twig-symfony" => [ "Verified locally", "unwrap(?Environment $env = null)" ],
      "pytest-cheme" => [ "Review required", "pytest.approx(want)" ],
      "serde-json-cardano" => [ "Verified locally", ".parse::<Number>()" ]
    }.each do |id, (label, change)|
      visit findings_path(anchor: id)
      within("li:target .findings__investigation") do
        assert_selector ".badge", text: label
        click_link href: finding_path(id, anchor: "investigation")
      end
      assert_current_path %r{/findings/#{id}#investigation\z}, url: true
      assert_selector "#investigation .badge", text: label
      find("#investigation summary", text: "Proposed patch").click
      assert_selector ".patch__addition", text: change
      assert_no_horizontal_overflow
    end
  end

  test "mobile visitors can read the structured array warning and open the related pandas finding" do
    open_bookmarked_finding "pandas-xarray"
    assert_selector ".finding__output", text: "pandas.errors.Pandas4Warning"
    assert_selector ".finding__output", text: "arr.astype(object) for tuples."
    assert_no_horizontal_overflow
    click_link href: finding_path("pandas-index")
    assert_current_path finding_path("pandas-index")
    assert_link href: finding_path("pandas-xarray")
    assert_no_horizontal_overflow
  end

  test "mobile visitors can read the missing gzip argument and follow a related Python finding" do
    open_bookmarked_finding "starlette"
    assert_selector ".finding__output", text: "missing 1 required keyword-only argument: 'thread_minimum_size'"
    assert_selector ".finding__comparison", text: "The test passed locally with a 128 KiB default"
    assert_no_horizontal_overflow
    click_link href: finding_path("anthropic-pydantic-ai")
    assert_current_path finding_path("anthropic-pydantic-ai")
  end

  test "mobile visitors can read the PEFT warning and return to the Python findings" do
    open_bookmarked_finding "transformers"
    assert_selector ".finding__output", text: "FutureWarning: `past_key_values` is deprecated"
    assert_selector ".finding__output", text: "Use `cache` instead."
    assert_no_horizontal_overflow
    click_link "All findings"
    assert_current_path findings_path
    assert_no_selector "html[aria-busy='true'], html[data-turbo-preview]", visible: :all
    click_link href: "#language-python"
    assert_selector "h2:target", text: "Python"
    assert_link href: finding_path("transformers")
  end

  test "mobile visitors can read Pest Rector’s type error from the PHP-Parser bookmark" do
    open_bookmarked_finding "php-parser"
    assert_selector "pre", text: "PhpParser\\Node\\ArgPlaceholder"
    assert_link href: finding_path("commonmark")
    assert_link href: finding_path("composer")
    assert_no_horizontal_overflow
  end

  test "mobile visitors can read the phpdotenv missing quote error and follow related PHP findings" do
    open_bookmarked_finding "phpdotenv"
    assert_selector "pre", text: "Encountered a missing closing quote"
    assert_selector "pre", text: "src/Parser/Parser.php:30"
    assert_link href: finding_path("commonmark")
    assert_link href: finding_path("composer")
    assert_no_horizontal_overflow
  end

  test "mobile visitors can read both PHPStan diagnostics from the CBOR bookmark" do
    open_bookmarked_finding "phpstan-infinite"
    assert_selector "pre", text: "DoublePrecisionFloatObject.php,line=26"
    assert_selector "pre", text: "SinglePrecisionFloatObject.php,line=26"
    assert_selector "pre", text: 'Comparison operation "<" between -INF and 0 is always true.'
    assert_no_horizontal_overflow
  end

  test "mobile visitors can read the Twig return type error from a bookmarked finding" do
    open_bookmarked_finding "twig"
    assert_selector "pre", text: "Return value must be of type string, Twig\\Markup returned"
    assert_link href: finding_path("commonmark")
    assert_no_horizontal_overflow
    click_link href: finding_path("twig-symfony")
    assert_current_path finding_path("twig-symfony")
    assert_selector ".finding__output", text: "ArgumentCountError: Too few arguments"
    assert_link href: finding_path("twig")
    assert_no_horizontal_overflow
  end

  test "mobile visitors can follow related PHP findings and return to the index" do
    open_bookmarked_finding "symfony"
    assert_selector "pre", text: "TypeError: EonX\\EasyServerless"
    assert_link href: finding_path("commonmark")
    assert_no_horizontal_overflow
    click_link href: finding_path("composer")
    assert_current_path finding_path("composer")
    assert_selector "pre", text: "Pool::getAllSecurityRemovedPackageVersions()"
    assert_link href: finding_path("doctrine-orm")
    assert_no_horizontal_overflow
    click_link "All findings"
    click_link href: finding_path("guzzle-psr7")
    assert_current_path finding_path("guzzle-psr7")
    assert_selector "pre", text: "Header value must be a string or array of strings but integer provided."
    assert_link href: finding_path("commonmark")
    assert_no_horizontal_overflow
    click_link "All findings"
    click_link href: finding_path("laravel-framework")
    assert_current_path finding_path("laravel-framework")
    assert_selector "pre", text: "Failed asserting that actual size 9 matches expected size 6."
    assert_selector "h2", text: "Related findings"
    assert_link href: finding_path("composer")
    assert_no_horizontal_overflow
    click_link "All findings"
    click_link "Monolog 3.13 makes Le Phare Import fail on its first log write"
    assert_current_path finding_path("monolog")
    assert_selector "pre", text: "$nextRotation must not be accessed before initialization"
    assert_link href: finding_path("composer")
    assert_no_horizontal_overflow
    click_link href: finding_path("commonmark")
    assert_current_path finding_path("commonmark")
    assert_selector "pre", text: "Typed property League\\CommonMark\\Node\\Node::$data must not be accessed before initialization"
    assert_link href: finding_path("composer")
    assert_no_horizontal_overflow
    click_link "Doctrine ORM 3.8 stops Zenstruck Filesystem from replacing a file with stored metadata"
    assert_current_path finding_path("doctrine-orm")
    assert_selector "pre", text: "InvalidType: Could not convert PHP value"
    assert_link href: finding_path("composer")
    assert_link href: finding_path("commonmark")
    assert_no_horizontal_overflow
    click_link "All findings"
    assert_current_path findings_path
    assert_no_horizontal_overflow
  end

  test "mobile visitors can read the Undici HTTP/2 bridge failure and follow related JavaScript findings" do
    open_bookmarked_finding "undici"
    assert_selector ".finding__output", text: "content-encoding=null"
    assert_selector ".finding__output", text: "302 !== 200"
    assert_selector ".finding__comparison", text: "Both passed locally with Undici’s PR 5860 revert"
    assert_selector "#investigation .badge--pass", text: "Verified locally"
    assert_link href: finding_path("pierre-highlights")
    assert_no_horizontal_overflow
    click_link href: finding_path("dayjs")
    assert_current_path finding_path("dayjs")
  end

  test "mobile visitors can read the Vitest separator mismatch and follow related JavaScript findings" do
    open_bookmarked_finding "vitest-stryker"
    assert_selector ".finding__output", text: 'mutantRun: {"status":"survived","nrOfTests":0}'
    assert_selector ".finding__comparison", text: "All 5 ran 0 tests (4 survived instead of killed, 1 failed nrOfTests)"
    assert_selector "#investigation .badge--pass", text: "Verified locally"
    assert_link href: finding_path("dayjs")
    assert_no_horizontal_overflow
    click_link href: finding_path("pierre-highlights")
    assert_current_path finding_path("pierre-highlights")
  end

  test "mobile visitors can read the hickory-server compile error and follow related Rust findings" do
    open_bookmarked_finding "hickory-server-iroh"
    assert_selector ".finding__output", text: "error[E0046]: not all trait items implemented, missing: `metrics_label`"
    assert_selector ".finding__comparison", text: "All 10 offline library tests passed locally with the 4-line fix"
    assert_selector "#investigation .badge--pass", text: "Verified locally"
    assert_link href: finding_path("chrono")
    assert_no_horizontal_overflow
    click_link href: finding_path("rust-bindgen")
    assert_current_path finding_path("rust-bindgen")
  end

  test "mobile visitors can compare Deno’s encoded and original npm imports" do
    open_bookmarked_finding "rust-url-deno"
    assert_selector ".finding__output", text: '<import { helper } from "npm:package@%5E1.2.3/subpath";'
    assert_selector ".finding__output", text: '>/* @ts-types="npm:@types/package@^1/subpath" */'
    assert_selector ".finding__comparison", text: "1 passed after a local revert"
    assert_no_horizontal_overflow
    click_link href: finding_path("rust-bindgen")
    assert_current_path finding_path("rust-bindgen")
  end

  test "desktop visitors can open a replay from a bookmarked link" do
    page.current_window.resize_to(1280, 800)
    visit findings_path(anchor: "rust-bindgen")
    assert_selector "li:target > a", text: "A bindgen cast stops Mesa Rusticl from compiling"
    assert_no_horizontal_overflow
    find("li:target > a").click
    assert_current_path finding_path("rust-bindgen")
    assert_no_horizontal_overflow
  end

  test "the Findings index and detail count separate views and actions" do
    visit findings_path(ref: "github-outreach")
    within("#puma") { click_link href: finding_path("puma") }
    assert_current_path finding_path("puma")
    click_link I18n.t("findings.show.connect")
    assert_current_path new_session_path
    assert_equal %w[findings_index_detail_clicked findings_index_viewed], AnalyticsCounter.where(referrer_category: "github-outreach").order(:metric).pluck(:metric)
    assert_equal 1, AnalyticsCounter.where(metric: "finding_viewed").sum(:total)
    assert_equal 1, AnalyticsCounter.where(metric: "finding_connect_clicked").sum(:total)
  end

  test "outreach applies to the landing page and its clicks without carrying into GitHub sign-in" do
    user = users(:one)
    stub_github_access(user, repositories: [])
    visit root_path(ref: "github-outreach")
    click_link I18n.t("home.show.setup")
    assert_current_path new_session_path
    with_github_sign_in(user) do
      click_button I18n.t("sessions.new.button")
      assert_current_path libraries_path
    end
    assert_link I18n.t("github.install")
    assert_equal %w[get_started_clicked homepage_viewed], AnalyticsCounter.where(referrer_category: "github-outreach").order(:metric).pluck(:metric)
    assert_equal 1, AnalyticsCounter.where(metric: "sign_in_started").sum(:total)
    assert_equal 1, AnalyticsCounter.where(metric: "returning_login").sum(:total)
    assert_not AnalyticsCounter.exists?(metric: "installation_created")
  end

  test "a visitor is counted by default and can opt out and back in" do
    visit root_path
    assert_selector "[data-controller=acquisition]"
    within("main") { click_link I18n.t("home.show.connect") }
    assert_current_path new_session_path
    assert_equal %w[connect_clicked homepage_viewed], AnalyticsCounter.order(:metric).pluck(:metric)
    visit privacy_path
    assert_text "Anonymous counting is on for this browser."
    click_button "Opt out of counting"
    assert_text "This browser is opted out."
    visit root_path
    assert_no_selector "[data-controller=acquisition]"
    visit privacy_path
    click_button "Turn counting on"
    assert_text "Anonymous counting is on for this browser."
  end

  test "the home page fits a desktop window" do
    page.current_window.resize_to(1280, 800)
    visit root_path
    assert_selector ".agent-example"
    assert_no_horizontal_overflow
    click_link I18n.t("home.show.setup")
    assert_current_path new_session_path
    assert_button I18n.t("sessions.new.button")
    assert_no_horizontal_overflow
  end

  test "browser monitoring follows Turbo navigation using the route from Rails" do
    Rails.configuration.x.stub(:appsignal_frontend_key, "synthetic-browser-key") do
      visit root_path
      assert_selector 'meta[name="appsignal"][data-route="/"]', visible: :all
      assert page.evaluate_script("!!localStorage.getItem('appsignal_anonymous_id')")
      page.execute_script("window.sameDocument = true")
      within("main") { click_link I18n.t("shared.privacy") }
      assert_current_path privacy_path, wait: 5
      assert_selector 'meta[name="appsignal"][data-route="/privacy"]', visible: :all
      assert page.evaluate_script("window.sameDocument")
    end
  end

  test "the historical replay settles from Running to each result" do
    visit root_path
    within ".replay__results" do
      assert_no_selector ".replay__running", visible: :visible, wait: 5
      assert_selector "dd > .badge--fail", text: I18n.t("home.replay.failed")
      assert_selector "dd > .badge--pass", text: I18n.t("test_outcomes.pass"), count: 2
    end
  end

  test "a visitor can read the privacy page before setup on a phone" do
    visit root_path
    within "main" do
      click_link I18n.t("shared.privacy")
    end
    assert_current_path privacy_path
    assert_selector "h1", text: I18n.t("privacy.show.title")
    assert_link I18n.t("privacy.show.contact.issues"), href: "#{Rails.configuration.x.source_url}/issues"
    assert_no_horizontal_overflow
  end

  private

  def open_bookmarked_finding(id)
    visit findings_path(anchor: id)
    within("li:target") { click_link href: finding_path(id) }
    assert_current_path finding_path(id)
  end

  def assert_keyboard_copy(label)
    button = find("button[aria-label='#{label}']")
    button.send_keys(:enter)
    within(button.ancestor(".code-block")) do
      assert_selector "[aria-live=polite]", text: I18n.t("shared.copied"), visible: :all
    end
  end

  def assert_no_horizontal_overflow
    assert page.evaluate_script("document.documentElement.scrollWidth <= window.innerWidth")
  end
end
