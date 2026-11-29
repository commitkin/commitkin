require "application_system_test_case"

class GemSetupTest < ApplicationSystemTestCase
  setup do
    @user = users(:one)
    @producer = repositories(:one)
    @app = create(:repository, github_installation: @producer.github_installation, name: "storefront", default_branch: "main")
    stub_github_access(@user, repositories: [ @producer, @app ])
    stub_github_organization_membership(@user, @producer.owner, role: "admin")
    stub_github_installation_token(@producer.github_installation)
  end

  test "an admin registers a gem, fixes an invalid gemspec, and verifies a consumer's command" do
    sign_in_via_github(@user)
    assert_selector "h2", text: I18n.t("libraries.index.empty.title")
    click_link I18n.t("libraries.index.register"), match: :first

    select @producer.full_name, from: I18n.t("libraries.new.repository")
    fill_in Library.human_attribute_name(:name), with: "billing"
    fill_in Library.human_attribute_name(:gemspec_path), with: "billing"
    click_button I18n.t("libraries.new.submit")
    assert_selector "[aria-invalid=true]#library_gemspec_path"

    fill_in Library.human_attribute_name(:gemspec_path), with: "billing.gemspec"
    click_button I18n.t("libraries.new.submit")
    assert_selector "h1", text: "billing"
    assert_text I18n.t("libraries.show.checklist.heading")

    consumer = create(:consumer, library: @producer.library, repository: @app)
    visit current_path
    click_link "storefront"
    assert_selector "h1", text: @app.full_name
    assert_field "workflow-path", with: ".github/workflows/#{Execution::WORKFLOW}"

    stub_request(:get, "https://api.github.com/repos/#{@producer.full_name}/branches/main").to_return_json(body: { commit: { sha: "a" * 40 } })
    fill_in Consumer.human_attribute_name(:command), with: "bundle exec rspec spec/billing"
    click_button I18n.t("consumers.show.verify.submit")
    assert_text I18n.t("consumers.verifications.create.started")
    assert_selector ".badge", text: I18n.t("coverage_states.verifying")

    consumer.latest_verification.report!("error" => "build_failed", "detail" => "gem build: exit 1")
    visit current_path
    assert_selector ".badge", text: I18n.t("coverage_states.setup_failed")
    assert_text I18n.t("reasons.build_failed")
    assert_text "gem build: exit 1"
  end
end
