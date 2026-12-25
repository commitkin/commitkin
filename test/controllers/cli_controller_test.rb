require "test_helper"

class CLIControllerTest < ActionDispatch::IntegrationTest
  setup { @digests = { "darwin-arm64" => "a" * 64, "linux-amd64" => "b" * 64 } }

  test "anyone can download the CLI and verify each platform's digest" do
    RunnerRelease.stub(:digests, @digests) { get cli_path }

    assert_response :success
    assert_select "#cli-devices", count: 0
    assert_select "code", "commitkin login"
    assert_select "a[href=?]", cli_login_path, text: I18n.t("cli.setup.enter")
    assert_select "section[aria-labelledby=cli-usage] code", text: "commitkin check"
    assert_select "section[aria-labelledby=cli-usage] p", text: /JSON by default.*--human/
    assert_select "section[aria-labelledby=cli-usage] code", text: "commitkin check --human"
    assert_select "code", text: /--json/, count: 0
    assert_select "code", text: /curl -fsSL .*install\.sh/, count: 0
    @digests.each do |platform, digest|
      assert_select "h3", I18n.t("cli.platforms.#{platform}")
      assert_select "a[href=?][download]", runner_binary_path(digest:, platform:)
      assert_select "code.sha", digest
    end
    assert_select "a[href=?]", new_session_path, text: I18n.t("navigation.sign_in")
  end

  test "only the signed-in user's connected devices are listed for revocation" do
    user = users(:one)
    authorized_at = Time.utc(2026, 1, 5, 17, 4)
    travel_to(authorized_at) { user.cli_sessions.issue!(device_name: "Laptop") }
    users(:two).cli_sessions.issue!(device_name: "Desktop")
    sign_in_as user

    get cli_path

    assert_response :success
    assert_equal "no-store", response.headers["Cache-Control"]
    assert_select "#cli-devices" do
      assert_select "strong", count: 1
      assert_select "strong", text: "Laptop"
      assert_select "time[data-local=time][datetime=?]", authorized_at.iso8601, text: "January 5, 2026 5:04 PM UTC"
      assert_select "form[action=?]", cli_device_path(user.cli_sessions.sole)
    end
  end

  test "the setup guide connects skill installation, prompts and downstream discovery" do
    get cli_path

    assert_response :success
    assert_select "meta[name=description][content=?]", I18n.t("cli.show.description")
    assert_select "#agent-setup h1", I18n.t("cli.show.title")
    assert_select ".cli-topics a" do |links|
      assert_equal %w[#start #install-skills #consumers #investigate #migrate], links.map { it["href"] }
    end
    assert_select "main a[href='#mcp'], main [aria-labelledby=mcp]", count: 0
    assert_select "#install-skills", I18n.t("shared.install_agent_skill")
    assert_select "section[aria-labelledby=install-skills] a[href=?]", "#{Rails.configuration.x.docs_url}#give-your-agent-the-skill"
    assert_select ".cli-agents .code-block", 3 do |blocks|
      %w[codex claude cursor].zip(blocks).each do |agent, block|
        label = I18n.t("cli.agents.copy", agent: I18n.t("cli.agents.#{agent}"))
        assert_select block, "[data-clipboard-target=source]", "commitkin skills install #{agent}"
        assert_select block, "button[aria-label=?]", label
      end
    end
    assert_select "section[aria-labelledby=install-skills] a[href=?]", "#{Rails.configuration.x.source_url}/tree/master/.agents/skills/commitkin-check", text: I18n.t("cli.agents.name")
    assert_select "a[href*='/.agents/skills/']", count: 1
    %w[check investigate].each do |task|
      assert_select ".cli-skills code", text: I18n.t("application.agent_prompt.#{task}.text")
    end
    %w[cli-download consumers cli-usage investigate migrate release guides].each do |anchor|
      assert_select "a[href=?]", "##{anchor}"
      assert_select "##{anchor}", 1
    end
    assert_select "section[aria-labelledby=migrate]" do
      assert_select "code", "commitkin migrate init --package ai --to 7.0.164"
      assert_select "code", "commitkin migrate init --ecosystem python --package click --to 8.2.1"
      assert_select "code", "commitkin migrate init --ecosystem php --package monolog/monolog --to 3.9.0"
      assert_select "code", "commitkin migrate init --ecosystem go --package github.com/joho/godotenv --to v1.5.1"
      assert_select "code", "commitkin migrate init --ecosystem rust --package unicode-width --to 0.2.0"
      assert_select "code", "commitkin migrate init --ecosystem rubygems --package rack --to 3.2.9"
      assert_select "p", text: /no Commitkin account/
      assert_select "a[href=?]", "#{Rails.configuration.x.docs_url}#verify-a-migration"
    end
    assert_select "section[aria-labelledby=release]" do
      assert_select "p", text: I18n.t("cli.migrations.release.body")
      assert_select "p", text: /npm and Ruby.*without installing the upgrade or running tests/
      assert_select "a[href=?]", "#{Rails.configuration.x.docs_url}#check-a-release-across-applications"
    end
    assert_select "section[aria-labelledby=guides]" do
      assert_select "p", text: I18n.t("cli.migrations.guides.permission")
      assert_select "p", text: /original upgrade verdict unchanged/
      assert_select "a[href=?]", "#{Rails.configuration.x.docs_url}#compare-migration-guides-across-a-release"
    end
    assert_select "section[aria-labelledby=consumers]" do
      assert_select "p", text: I18n.t("cli.checks.discovery.description")
      assert_select "code", "commitkin consumers"
      assert_select "code", "commitkin consumers --human"
      assert_select "code", "commitkin consumers --consumer owner/app"
      assert_select "a[href=?]", "#{Rails.configuration.x.docs_url}#discover-downstream-tests-before-editing"
    end
  end

  test "a self-hosted CLI page points the CLI to its configured origin" do
    Rails.configuration.x.stub(:compatibility_origin, "https://commitkin.example.org") do
      get cli_path
    end

    assert_select "code", text: "export COMMITKIN_URL=https://commitkin.example.org"
  end

  test "hosted CLI advertises the installer and serves it to anonymous shells" do
    host! PublicHosts::APP
    https!
    get cli_path
    assert_select "section[aria-labelledby=investigate]" do
      run = "commitkin investigate --run RUN_UUID"
      assert_select "code", text: "commitkin investigate"
      assert_select "code", text: "commitkin investigate --pr https://github.com/owner/package/pull/42"
      assert_select "code", text: run
      assert_select "code", text: "#{run} --diff"
      [ "--reproduce", "--consumer-patch /tmp/app.diff", "--producer-patch /tmp/package.diff" ].each do |action|
        assert_select "code", text: "#{run} --execution EXECUTION_UUID #{action}"
      end
      assert_select "a[href=?]", cli_path(anchor: "install-skills")
      assert_select "a[href=?]", "#{Rails.configuration.x.docs_url}#reproduce-and-verify-a-patch"
      assert_select "a[href=?]", "#{Rails.configuration.x.docs_url}#reusing-an-immutable-image"
    end
    assert_select "code", text: "curl -fsSL https://app.commitkin.com/install.sh | sh"
    assert_select "code", text: /COMMITKIN_URL/, count: 0

    get cli_installer_path
    assert_response :success
    assert_equal "text/plain", response.media_type
    assert_equal Rails.root.join("script/install.sh").read, response.body

    host! PublicHosts::MARKETING
    get cli_installer_path
    assert_response :not_found
  end

  test "the page explains how to proceed when the CLI has not been built" do
    RunnerRelease.stub(:digests, {}) { get cli_path }

    assert_select ".empty-state", text: /#{I18n.t("cli.setup.download.unavailable")}/
  end
end
