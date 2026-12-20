require "application_system_test_case"

class CLITokenTest < ApplicationSystemTestCase
  setup do
    @user = users(:one)
    stub_github_access(@user)
    stub_github_organization_membership(@user, github_installations(:one).account.login, role: "admin")
  end

  test "the failing run offers one copyable evidence command" do
    run = create(:comparison, library: create(:library, repository: repositories(:one)), status: "completed", conclusion: "failure", completed_at: Time.current)
    sign_in_via_github(@user)
    visit comparison_path(run)
    within("section[aria-labelledby=investigate]") do
      assert_selector ".code-block", count: 1
      assert_text "commitkin investigate --run #{run.id}"
      assert_no_text "--json"
      find("button[aria-label='#{I18n.t("shared.copy")}']").click
      assert_selector "[data-clipboard-target=status]", text: I18n.t("shared.copied"), visible: :all
    end
  end

  test "a token is shown once, can be copied, replaced and revoked" do
    RunnerRelease.stub(:digests, {}) do
      sign_in_via_github(@user)
      visit cli_path

      click_button I18n.t("cli.token.create")
      token = find("#cli-token-value").value
      assert_match(/\Acommitkin_[0-9a-f]{64}\z/, token)
      within("#cli_token") do
        page.execute_script("window.copies = []; navigator.clipboard.writeText = async text => window.copies.push(text)")
        button = find_button(I18n.t("shared.copy"))
        width = button.rect.width
        button.click
        button.assert_text :visible, I18n.t("shared.copied")
        assert_equal width, button.rect.width
        assert_selector "[aria-live=polite]", text: I18n.t("shared.copied"), visible: :all
        button.click
        button.assert_text :visible, I18n.t("shared.copied")
        assert_equal [ token, token ], page.evaluate_script("window.copies")
        button.assert_text :visible, I18n.t("shared.copy"), wait: 4
      ensure
        page.execute_script("delete navigator.clipboard.writeText; delete window.copies")
      end

      accept_confirm(I18n.t("cli.token.replace_confirm")) { click_button I18n.t("cli.token.replace") }
      assert_no_field "cli-token-value", with: token

      accept_confirm(I18n.t("cli.token.revoke_confirm")) { click_button I18n.t("cli.token.revoke") }
      assert_text I18n.t("cli_tokens.destroy.revoked")
      assert_button I18n.t("cli.token.create")
      assert_nil @user.reload.cli_token_digest
    end
  end

  test "a denied token copy selects the token without claiming success" do
    sign_in_via_github(@user)
    visit cli_path
    click_button I18n.t("cli.token.create")
    within("#cli_token") do
      field = find("#cli-token-value")
      page.execute_script(<<~JS)
        navigator.clipboard.writeText = async () => {
          delete navigator.clipboard.writeText
          throw new DOMException("Clipboard denied", "NotAllowedError")
        }
      JS
      click_button I18n.t("shared.copy")
      assert_text I18n.t("shared.copy_manually")
      assert_selector ".copy-field button", exact_text: I18n.t("shared.copy")
      assert_equal [ 0, field.value.length ], field.evaluate_script("[this.selectionStart, this.selectionEnd]")
    end
  end
end
