require "application_system_test_case"

class CLITokenTest < ApplicationSystemTestCase
  setup do
    @user = users(:one)
    stub_github_access(@user)
    stub_github_organization_membership(@user, github_installations(:one).account.login, role: "admin")
  end

  test "the failing run offers separate copy actions for the CLI and agent" do
    run = create(:comparison, library: create(:library, repository: repositories(:one)), status: "completed", conclusion: "failure", completed_at: Time.current)
    sign_in_via_github(@user)
    visit comparison_path(run)
    within("section[aria-labelledby=investigate]") do
      all(".code-block", count: 2).each do |block|
        within(block) do
          assert_text "commitkin investigate --run #{run.id}"
          assert_no_text "--json"
          find("button[aria-label='#{I18n.t("shared.copy")}']").click
          assert_selector "[data-clipboard-target=status]", text: I18n.t("shared.copied"), visible: :all
        end
      end
    end
  end

  test "a token is shown once, can be copied, replaced and revoked" do
    RunnerRelease.stub(:digests, {}) do
      sign_in_via_github(@user)
      visit cli_path

      click_button I18n.t("cli.token.create")
      token = find("#cli-token-value").value
      assert_match(/\Acommitkin_[0-9a-f]{64}\z/, token)
      within("#cli_token") { click_button I18n.t("shared.copy") }
      assert_selector "[data-clipboard-target=status]", text: I18n.t("shared.copied"), visible: :all

      accept_confirm(I18n.t("cli.token.replace_confirm")) { click_button I18n.t("cli.token.replace") }
      assert_no_field "cli-token-value", with: token

      accept_confirm(I18n.t("cli.token.revoke_confirm")) { click_button I18n.t("cli.token.revoke") }
      assert_text I18n.t("cli_tokens.destroy.revoked")
      assert_button I18n.t("cli.token.create")
      assert_nil @user.reload.cli_token_digest
    end
  end
end
