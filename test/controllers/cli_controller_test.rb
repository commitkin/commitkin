require "test_helper"

class CLIControllerTest < ActionDispatch::IntegrationTest
  setup { @digests = { "darwin-arm64" => "a" * 64, "linux-amd64" => "b" * 64 } }

  test "anyone can download the CLI and verify each platform's digest" do
    RunnerRelease.stub(:digests, @digests) { get cli_path }

    assert_response :success
    assert_select "main p", text: /COMMITKIN_TOKEN/
    assert_select "section[aria-labelledby=cli-usage] code", text: "commitkin check"
    assert_select "section[aria-labelledby=cli-usage] p", text: /CLI 2\.0.*--human.*CLI 1\.x/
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
      assert_select "a[href=?]", "#{Rails.configuration.x.docs_url}#give-your-agent-the-skill"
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

  test "a signed-in user creates a token that is shown once through a Turbo Stream" do
    sign_in_as users(:one)

    post cli_token_path, as: :turbo_stream

    assert_response :success
    assert_equal "no-store", response.headers["Cache-Control"]
    assert_select "turbo-stream[action=replace][target=cli_token]" do
      assert_select "template input#cli-token-value[readonly]"
    end
    assert users(:one).reload.cli_token_digest
  end

  test "revoking a token signs out the CLI and confirms it" do
    sign_in_as users(:one)
    users(:one).rotate_cli_token!

    delete cli_token_path

    assert_redirected_to cli_path
    assert_nil users(:one).reload.cli_token_digest
    assert_equal I18n.t("cli_tokens.destroy.revoked"), flash[:notice]
  end

  test "the page explains how to proceed when the CLI has not been built" do
    RunnerRelease.stub(:digests, {}) { get cli_path }

    assert_select ".empty-state", text: /#{I18n.t("cli.show.download.unavailable")}/
  end
end
