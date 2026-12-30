require "test_helper"

class ConsumersControllerTest < ActionDispatch::IntegrationTest
  setup do
    @user = users(:one)
    @producer = repositories(:one)
    @app = create(:repository, github_installation: @producer.github_installation)
    @consumer = create(:consumer, library: create(:library, repository: @producer), repository: @app)
    sign_in_as @user
    stub_github_access(@user, repositories: [ @producer, @app ])
  end

  test "an admin sees setup steps and the verification form" do
    stub_github_organization_membership(@user, @producer.owner, role: "admin")

    get consumer_path(@consumer)

    assert_response :success
    assert_select "section[aria-labelledby=environment] a[href=?]", runner_workflow_path
    assert_select "section[aria-labelledby=environment] + section[aria-labelledby=workflow] input#workflow-path[value=?]", ".github/workflows/#{Execution::WORKFLOW}"
    assert_select "section[aria-labelledby=workflow] + section[aria-labelledby=verify] form[action=?]", consumer_verification_path(@consumer)
    assert_select "turbo-cable-stream-source"
  end

  test "an npm consumer with a discovery issue explains it and cannot be submitted" do
    stub_github_organization_membership(@user, @producer.owner, role: "admin")
    @consumer.library.becomes!(Library::Npm).update!(name: "@acme/tool", manifest_path: "package.json")
    @consumer.update!(lockfile: "package-lock.json", discovery_issue: "npm_alias")
    RunnerRelease.stub(:digests, { "linux-amd64" => "a" * 64 }) { get runner_workflow_path }
    assert_response :success
    default_image = YAML.safe_load(response.body).dig("jobs", "downstream", "env").fetch("COMMITKIN_NPM_IMAGE")

    get consumer_path(@consumer)

    assert_response :success
    assert_select "p.flash--alert[role=alert]", text: I18n.t("activerecord.errors.models.consumer.attributes.base.npm_alias")
    assert_select "select[name=?] option", "consumer[framework]", count: Library::Npm.new.frameworks.size
    assert_select "input[type=submit][disabled]"
    assert_select "dt code", text: "COMMITKIN_NPM_IMAGE"
    assert_select "section[aria-labelledby=environment] dd code", text: default_image
  end

  test "a failed verification shows the base failure output" do
    stub_github_organization_membership(@user, @producer.owner, role: "admin")
    @consumer.update!(state: "setup_failed", configuration_key: SecureRandom.uuid, command: "bundle exec rspec")
    verification = create(:execution, consumer: @consumer, status: "baseline_failure", finished_at: Time.current,
      evidence: { "base" => [ { "status" => "fail", "failure" => "undefined method total" } ] })

    get consumer_path(@consumer)

    assert_select "#attempt + .cluster time[data-local=time-ago][datetime=?]", verification.created_at.utc.iso8601, text: / UTC\z/
    assert_select "#attempt ~ .code-block pre", text: "undefined method total"
  end

  test "a Rust verification shows the crate version Cargo selected" do
    stub_github_organization_membership(@user, @producer.owner, role: "admin")
    @consumer.library.becomes!(Library::Rust).update!(manifest_path: "Cargo.toml")
    @consumer.reload.update!(state: "enabled", configuration_key: SecureRandom.uuid, command: "cargo test")
    create(:execution, consumer: @consumer, evidence: { "base" => [ { "status" => "pass", "selected_version" => "1.2.0" } ] })

    get consumer_path(@consumer)

    assert_select "#attempt ~ p", text: I18n.t("consumers.show.rust_selected", version: "1.2.0")
  end

  test "a member sees the consumer but cannot verify it" do
    stub_github_organization_membership(@user, @producer.owner, role: "member")

    get consumer_path(@consumer)
    assert_select "form[action=?]", consumer_verification_path(@consumer), count: 0

    post consumer_verification_path(@consumer), params: { consumer: { command: "bundle exec rspec" } }
    assert_redirected_to libraries_path
    assert_equal I18n.t("access.denied"), flash[:alert]
  end

  test "a consumer whose package is invisible is not found" do
    stub_github_access(@user, repositories: [ @app ])

    get consumer_path(@consumer)

    assert_response :not_found
  end

  test "disabling stops testing the app" do
    membership = stub_github_organization_membership(@user, @producer.owner, role: "admin")
    @consumer.update!(state: "enabled", configuration_key: SecureRandom.uuid, command: "bundle exec rspec")

    delete consumer_verification_path(@consumer)

    assert_redirected_to consumer_path(@consumer)
    assert_requested membership, times: 1
    assert @consumer.reload.discovered?
    assert_equal I18n.t("consumers.verifications.destroy.disabled"), flash[:notice]
  end

  test "a consumer with a matching verified shared recipe surfaces it with a link to inspect" do
    stub_github_organization_membership(@user, @producer.owner, role: "member")
    recipe = create(:setup_recipe, ecosystem: "ruby", consumer_repo: @app.full_name,
      upstream_packages: [ @consumer.library.name ], base_pass_count: 42, median_runtime_s: 15.2)

    get consumer_path(@consumer)

    assert_response :success
    assert_select "#shared-recipe", I18n.t("consumers.show.shared_recipe.heading")
    assert_select "a[href=?]", setup_recipe_path(recipe), text: I18n.t("consumers.show.shared_recipe.inspect")
  end
end
