require "application_system_test_case"

class PackageSetupTest < ApplicationSystemTestCase
  setup do
    @user = users(:one)
    @producer = repositories(:one)
    @app = create(:repository, github_installation: @producer.github_installation, name: "storefront", default_branch: "main")
    stub_github_access(@user, repositories: [ @producer, @app ])
    stub_github_organization_membership(@user, @producer.owner, role: "admin")
    stub_github_installation_token(@producer.github_installation)
  end

  test "an admin registers a nested Composer library and verifies the app's PHPUnit command" do
    stub_request(:get, "https://api.github.com/repos/#{@producer.full_name}/contents/prices/composer.json")
      .with(query: { ref: @producer.default_branch }).to_return_json(body: { type: "file", content: Base64.strict_encode64({ name: "acme/prices" }.to_json) })
    visit root_path
    assert_text "PHP Composer package"
    sign_in_via_github(@user)
    click_link I18n.t("libraries.index.register"), match: :first
    select @producer.full_name, from: I18n.t("libraries.new.repository")
    select "Rust (Cargo)", from: Library.human_attribute_name(:ecosystem)
    select "PHP (Composer)", from: Library.human_attribute_name(:ecosystem)
    assert_field Library.human_attribute_name(:manifest_path), with: ""
    fill_in Library.human_attribute_name(:manifest_path), with: "prices/composer.json"
    click_button I18n.t("libraries.new.submit")
    assert_selector "h1", text: "acme/prices"
    consumer = create(:consumer, library: @producer.reload.library, repository: @app, lockfile: "shop/composer.lock")
    visit consumer_path(consumer)
    assert_text "COMMITKIN_PHP_IMAGE"
    fill_in Consumer.human_attribute_name(:command), with: "php vendor/bin/phpunit --testsuite unit"
    stub_request(:get, "https://api.github.com/repos/#{@producer.full_name}/branches/#{@producer.default_branch}").to_return_json(body: { commit: { sha: "a" * 40 } })
    click_button I18n.t("consumers.show.verify.submit")
    assert_text I18n.t("consumers.verifications.create.started")
  end

  test "an admin registers a nested Rust crate and verifies an integration test" do
    stub_request(:get, "https://api.github.com/repos/#{@producer.full_name}/contents/prices/Cargo.toml")
      .with(query: { ref: @producer.default_branch }).to_return_json(body: { type: "file", content: Base64.strict_encode64("[package]\nname='prices'") })
    stub_request(:get, "https://api.github.com/repos/#{@producer.full_name}/contents/Cargo.toml")
      .with(query: { ref: @producer.default_branch }).to_return(status: 404)
    visit root_path
    assert_text "Rust crate"
    sign_in_via_github(@user)
    click_link I18n.t("libraries.index.register"), match: :first
    select @producer.full_name, from: I18n.t("libraries.new.repository")
    select "Rust (Cargo)", from: Library.human_attribute_name(:ecosystem)
    fill_in Library.human_attribute_name(:manifest_path), with: "prices/Cargo.toml"
    click_button I18n.t("libraries.new.submit")
    assert_selector "h1", text: "prices"
    consumer = create(:consumer, library: @producer.reload.library, repository: @app, lockfile: "Cargo.lock")
    visit consumer_path(consumer)
    assert_text "COMMITKIN_RUST_IMAGE"
    fill_in Consumer.human_attribute_name(:command), with: "cargo test --test checkout total -- --exact"
    stub_request(:get, "https://api.github.com/repos/#{@producer.full_name}/branches/#{@producer.default_branch}").to_return_json(body: { commit: { sha: "a" * 40 } })
    click_button I18n.t("consumers.show.verify.submit")
    assert_text I18n.t("consumers.verifications.create.started")
  end

  test "an admin registers a nested Go module and sees its selected version after verification" do
    name = "example.org/prices/v3"
    stub_request(:get, "https://api.github.com/repos/#{@producer.full_name}/contents/v3/go.mod")
      .with(query: { ref: @producer.default_branch })
      .to_return_json(body: { type: "file", content: Base64.strict_encode64("module #{name}\ngo 1.27") })
    %w[v3/go.work go.work].each do |path|
      stub_request(:get, "https://api.github.com/repos/#{@producer.full_name}/contents/#{path}")
        .with(query: { ref: @producer.default_branch }).to_return(status: 404)
    end
    visit root_path
    assert_text "Go module"
    sign_in_via_github(@user)
    click_link I18n.t("libraries.index.register"), match: :first
    select @producer.full_name, from: I18n.t("libraries.new.repository")
    select "Go modules", from: Library.human_attribute_name(:ecosystem)
    fill_in Library.human_attribute_name(:manifest_path), with: "v3/go.mod"
    click_button I18n.t("libraries.new.submit")
    assert_selector "h1", text: name
    consumer = create(:consumer, library: @producer.reload.library, repository: @app, lockfile: "api/go.mod", locked_version: "v3.1.0")
    visit consumer_path(consumer)
    assert_text "requires v3.1.0"
    assert_text "COMMITKIN_GO_IMAGE"
    fill_in Consumer.human_attribute_name(:command), with: "go test ./..."
    stub_request(:get, "https://api.github.com/repos/#{@producer.full_name}/branches/#{@producer.default_branch}").to_return_json(body: { commit: { sha: "a" * 40 } })
    click_button I18n.t("consumers.show.verify.submit")
    assert_text I18n.t("consumers.verifications.create.started")
    attempt = { "status" => "pass", "artifact" => "a" * 64, "installed" => "a" * 64, "dependencies" => "b" * 64, "selected_version" => "v3.2.0" }
    consumer.latest_verification.report!("base" => [ attempt ], "candidate" => [ attempt ])
    visit current_path
    assert_text "Go selected v3.2.0"
  end

  test "an admin registers a Python distribution and chooses unittest for a pip consumer" do
    stub_request(:get, "https://api.github.com/repos/#{@producer.full_name}/contents/pyproject.toml")
      .with(query: { ref: @producer.default_branch })
      .to_return_json(body: { type: "file", content: Base64.strict_encode64(%([project]\nname = "Checkout_Prices"\n)) })
    visit root_path
    assert_text "Python package"
    sign_in_via_github(@user)
    click_link I18n.t("libraries.index.register"), match: :first
    select @producer.full_name, from: I18n.t("libraries.new.repository")
    select "Python (PyPI)", from: Library.human_attribute_name(:ecosystem)
    fill_in Library.human_attribute_name(:manifest_path), with: "pyproject.toml"
    assert_no_field Library.human_attribute_name(:name)
    click_button I18n.t("libraries.new.submit")
    assert_selector "h1", text: "checkout-prices"
    consumer = create(:consumer, library: @producer.reload.library, repository: @app, lockfile: "requirements.txt")
    visit consumer_path(consumer)
    assert_text "COMMITKIN_PYTHON_IMAGE"
    select "unittest", from: Consumer.human_attribute_name(:framework)
    fill_in Consumer.human_attribute_name(:command), with: "python -m unittest discover"
    stub_request(:get, "https://api.github.com/repos/#{@producer.full_name}/branches/#{@producer.default_branch}").to_return_json(body: { commit: { sha: "a" * 40 } })
    click_button I18n.t("consumers.show.verify.submit")
    assert_text I18n.t("consumers.verifications.create.started")
    assert_equal "unittest", consumer.reload.framework
  end

  test "an admin registers a scoped npm package and verifies its existing Vitest command" do
    stub_request(:get, "https://api.github.com/repos/#{@producer.full_name}/contents/package.json")
      .with(query: { ref: @producer.default_branch })
      .to_return_json(body: { type: "file", content: Base64.strict_encode64({ name: "@storefront/prices" }.to_json) })
    sign_in_via_github(@user)
    click_link I18n.t("libraries.index.register"), match: :first
    select @producer.full_name, from: I18n.t("libraries.new.repository")
    select "npm", from: Library.human_attribute_name(:ecosystem)
    assert_no_field Library.human_attribute_name(:name)
    fill_in Library.human_attribute_name(:manifest_path), with: "package.json"
    click_button I18n.t("libraries.new.submit")
    assert_selector "h1", text: "@storefront/prices"
    consumer = create(:consumer, library: @producer.reload.library, repository: @app, lockfile: "package-lock.json")
    visit consumer_path(consumer)
    assert_text "COMMITKIN_NPM_IMAGE"
    select "Vitest", from: Consumer.human_attribute_name(:framework)
    fill_in Consumer.human_attribute_name(:command), with: "npm test"
    stub_request(:get, "https://api.github.com/repos/#{@producer.full_name}/branches/#{@producer.default_branch}").to_return_json(body: { commit: { sha: "a" * 40 } })
    click_button I18n.t("consumers.show.verify.submit")
    assert_text I18n.t("consumers.verifications.create.started")
    assert_equal "vitest", consumer.reload.framework
  end

  test "an admin registers a gem, fixes an invalid gemspec, and verifies a consumer's command" do
    sign_in_via_github(@user)
    assert_selector "h2", text: I18n.t("libraries.index.empty.title")
    click_link I18n.t("libraries.index.register"), match: :first

    select @producer.full_name, from: I18n.t("libraries.new.repository")
    select "RubyGems", from: Library.human_attribute_name(:ecosystem)
    fill_in Library.human_attribute_name(:name), with: "billing"
    fill_in Library.human_attribute_name(:manifest_path), with: "billing"
    click_button I18n.t("libraries.new.submit")
    assert_selector "[aria-invalid=true]#library_manifest_path"

    fill_in Library.human_attribute_name(:manifest_path), with: "billing.gemspec"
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
    assert_selector "section[aria-labelledby=attempt] time[title]", text: /ago/

    consumer.latest_verification.report!("error" => "build_failed", "detail" => "gem build: exit 1")
    visit current_path
    assert_selector ".badge", text: I18n.t("coverage_states.setup_failed")
    assert_text I18n.t("reasons.build_failed")
    assert_text "gem build: exit 1"
  end

  test "an admin reviews, invites, and dismisses suggested public Go consumers" do
    library = create(:library, repository: @producer, ecosystem: "go", name: "example.org/prices", manifest_path: "go.mod", public_discovery_refreshed_at: 2.minutes.ago)
    keep = create(:public_consumer_suggestion, library:, repository_full_name: "acme/cli-app", stars: 1_240,
      symbols: [ "example.org/prices.Calculate", "example.org/prices.Format" ],
      reasons: [ "Covers 2 new exported symbol(s) (2 total)", "1240 GitHub stars" ])
    drop = create(:public_consumer_suggestion, library:, repository_full_name: "other/tool", stars: 95,
      discovery_source: "symbol_gap", matched_gap_symbols: [ "example.org/prices.Rare" ],
      reasons: [ "References 1 uncovered exported symbol(s) (example.org/prices.Rare) in Go test files" ])

    sign_in_via_github(@user)
    visit library_path(library)

    assert_selector "#public-suggestions", text: I18n.t("libraries.show.public_suggestions.heading")
    assert_text keep.repository_full_name
    assert_text drop.repository_full_name
    assert_text I18n.t("libraries.show.public_suggestions.gap_badge")

    within("tr", text: drop.repository_full_name) do
      click_button I18n.t("libraries.show.public_suggestions.dismiss")
    end
    assert_text I18n.t("libraries.public_consumer_suggestions.destroy.dismissed")
    assert_no_text drop.repository_full_name

    within("tr", text: keep.repository_full_name) do
      click_link I18n.t("libraries.show.public_suggestions.invite")
    end
    assert_field I18n.t("enrollments.new.producer.target"), with: keep.repository_full_name
  end
end
