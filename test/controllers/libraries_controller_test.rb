require "test_helper"

class LibrariesControllerTest < ActionDispatch::IntegrationTest
  setup do
    @user = users(:one)
    @producer = repositories(:one)
    sign_in_as @user
  end

  test "someone without an installation is pointed at the GitHub App" do
    stub_request(:get, "https://api.github.com/user/installations").with(query: { per_page: "100" }).to_return_json(body: { installations: [] })

    get libraries_path

    assert_select ".empty-state h2", I18n.t("libraries.index.install.title")
    assert_select ".empty-state p", I18n.t("libraries.index.install.body")
  end

  test "the index lists visible packages with their coverage and latest verdict" do
    stub_github_access(@user)
    library = create(:library, repository: @producer, name: "billing")
    create(:consumer, :enabled, library:)
    create(:comparison, library:, status: "completed", completed_at: Time.current, conclusion: "failure")

    get libraries_path

    assert_select "a[href='/packages/new']", I18n.t("libraries.index.register")
    assert_select "a[href=?]", "/packages/#{library.id}", text: "billing"
    assert_select "td .meta", I18n.t("package_ecosystems.rubygems")
    assert_select "td", text: I18n.t("libraries.index.coverage", verified: 1, found: 1)
    assert_select ".badge--fail", I18n.t("checks.conclusions.failure")
  end

  test "an invalid gemspec re-renders the form with inline errors" do
    stub_github_access(@user)
    stub_github_organization_membership(@user, @producer.owner, role: "admin")

    post libraries_path, params: { library: { repository_id: @producer.id, ecosystem: "rubygems", name: "billing", manifest_path: "not a gemspec" } }

    assert_response :unprocessable_content
    assert_select "input#library_manifest_path[aria-invalid=true]"
    assert_select "#library_manifest_path_error"
  end

  test "the registration form asks for an ecosystem instead of preselecting one" do
    stub_github_access(@user)
    stub_github_organization_membership(@user, @producer.owner, role: "admin")

    get new_library_path

    assert_select "main p", I18n.t("libraries.new.description")
    assert_select "form[action='/packages'][method='post']"
    assert_select "select#library_ecosystem[required]" do
      assert_select "option:first-child[value='']", I18n.t("libraries.new.ecosystem_prompt")
      assert_select "option[selected]", false
    end
  end

  test "registering without an ecosystem re-renders the form with an ecosystem error" do
    stub_github_access(@user)
    stub_github_organization_membership(@user, @producer.owner, role: "admin")

    assert_no_difference "Library.count" do
      post libraries_path, params: { library: { repository_id: @producer.id, name: "billing", manifest_path: "billing.gemspec" } }
    end
    assert_response :unprocessable_content
    assert_select "select#library_ecosystem[aria-invalid=true]"
  end

  test "registering a repository that already has a package leaves the existing package in place" do
    stub_github_access(@user)
    stub_github_organization_membership(@user, @producer.owner, role: "admin")
    library = create(:library, repository: @producer, name: "billing")

    post libraries_path, params: { library: { repository_id: @producer.id, ecosystem: "rubygems", name: "other", manifest_path: "other.gemspec" } }

    assert_response :not_found
    assert_equal "billing", library.reload.name
  end

  test "registering a shared npm workspace member explains the unsupported manifest" do
    stub_github_access(@user)
    stub_github_organization_membership(@user, @producer.owner, role: "admin")
    stub_github_installation_token(@producer.github_installation)
    { "packages/prices/package.json" => { name: "@acme/prices" }, "package.json" => { workspaces: [ "packages/*" ] } }.each do |path, body|
      stub_request(:get, "https://api.github.com/repos/#{@producer.full_name}/contents/#{path}").with(query: { ref: @producer.default_branch })
        .to_return_json(body: { type: "file", content: Base64.strict_encode64(body.to_json) })
    end
    stub_request(:get, "https://api.github.com/repos/#{@producer.full_name}/contents/packages/package.json")
      .with(query: { ref: @producer.default_branch }).to_return(status: 404)

    assert_no_difference "Library.count" do
      post libraries_path, params: { library: { repository_id: @producer.id, ecosystem: "npm", manifest_path: "packages/prices/package.json" } }
    end
    assert_response :unprocessable_content
    assert_select "#library_manifest_path_error"
    assert_select "[data-package-registration-target=rubyName][hidden]"
  end

  test "a package in an invisible repository is not found" do
    stub_github_access(@user)

    get library_path(create(:library, repository: repositories(:two)))

    assert_response :not_found
  end

  test "a Python package page names its manifest and the lockfiles discovery reads" do
    stub_github_access(@user)
    stub_github_organization_membership(@user, @producer.owner, role: "member")
    library = create(:library, repository: @producer, ecosystem: "python", manifest_path: "pyproject.toml")

    get library_path(library)

    assert_select ".page-header__description", I18n.t("libraries.show.manifest", ecosystem: I18n.t("package_ecosystems.python"), path: "pyproject.toml")
    assert_select "#consumers + p", I18n.t("libraries.show.consumers.empty", package: library.name, lockfile: "uv.lock or requirements.txt")
  end

  test "a Go module page lists the version each consumer requires" do
    stub_github_organization_membership(@user, @producer.owner, role: "member")
    library = create(:library, repository: @producer, ecosystem: "go", name: "example.org/prices", manifest_path: "go.mod")
    consumer = create(:consumer, library:, direct: nil)
    stub_github_access(@user, repositories: [ @producer, consumer.repository ])

    get library_path(library)

    kind = I18n.t("libraries.show.consumers.unknown")
    assert_select "td", I18n.t("libraries.show.consumers.required", version: consumer.locked_version, kind:)
  end

  test "a member only sees internal consumers they can access and does not see producer enrollments" do
    stub_github_organization_membership(@user, @producer.owner, role: "member")
    library = create(:library, repository: @producer)
    visible_consumer = create(:consumer, library:)
    hidden_consumer = create(:consumer, library:, lockfile: "secret/Gemfile.lock")
    enrollment = create(:enrollment, producer: @producer, app: create(:repository, private: true))
    stub_github_access(@user, repositories: [ @producer, visible_consumer.repository ])

    get library_path(library)

    assert_response :success
    assert_includes response.body, visible_consumer.repository.name
    assert_not_includes response.body, hidden_consumer.repository.name
    assert_not_includes response.body, hidden_consumer.lockfile
    assert_not_includes response.body, enrollment.consumer_account.login
  end

  test "a member sees the package and recent runs without the invite action" do
    stub_github_access(@user)
    stub_github_organization_membership(@user, @producer.owner, role: "member")
    library = create(:library, repository: @producer)
    comparison = create(:comparison, library:)

    get library_path(library)

    assert_response :success
    assert_select "#runs + ul time[data-local=time-ago][datetime=?]", comparison.created_at.utc.iso8601, text: / UTC\z/
    assert_select "a[href=?]", new_enrollment_path(library_id: library.id), count: 0
  end

  test "a public Go package page shows suggested public consumers with transparency and admin controls" do
    stub_github_access(@user)
    stub_github_organization_membership(@user, @producer.owner, role: "admin")
    library = create(:library, repository: @producer, ecosystem: "go", name: "example.org/prices", manifest_path: "go.mod", public_discovery_refreshed_at: 5.minutes.ago)
    suggestion = create(:public_consumer_suggestion, library:, repository_full_name: "acme/cli-app", stars: 1200,
      symbols: [ "example.org/prices.Calculate", "example.org/prices.Format" ],
      reasons: [ "Covers 2 new exported symbol(s) (2 total)", "1200 GitHub stars" ])

    get library_path(library)

    assert_response :success
    assert_select "#public-suggestions", I18n.t("libraries.show.public_suggestions.heading")
    assert_select "a[href='https://github.com/acme/cli-app']", "acme/cli-app"
    assert_includes response.body, "Covers 2 new exported symbol(s)"
    assert_select "a[href=?]", new_enrollment_path(library_id: library.id, target: suggestion.repository_full_name), text: I18n.t("libraries.show.public_suggestions.invite")
    assert_select "form[action=?]", library_public_consumer_suggestion_path(library, suggestion)
    assert_select "form[action=?]", library_public_discovery_path(library)
  end

  test "a private Go package page omits public consumer suggestions" do
    @producer.update!(private: true)
    stub_github_access(@user)
    stub_github_organization_membership(@user, @producer.owner, role: "admin")
    library = create(:library, repository: @producer, ecosystem: "go", name: "example.org/prices", manifest_path: "go.mod")

    get library_path(library)

    assert_response :success
    assert_select "#public-suggestions", count: 0
  end

  test "a package page shows inherited shared setup recipes and verified recipe badges on matching consumers and suggestions" do
    stub_github_organization_membership(@user, @producer.owner, role: "admin")
    library = create(:library, repository: @producer, ecosystem: "go", name: "example.org/prices", manifest_path: "go.mod", public_discovery_refreshed_at: 5.minutes.ago)
    consumer = create(:consumer, library:)
    suggestion = create(:public_consumer_suggestion, library:, repository_full_name: "homeport/dyff")
    consumer_recipe = create(:setup_recipe, ecosystem: "go", consumer_repo: consumer.repository.full_name,
      upstream_packages: [ library.name, "github.com/spf13/cobra" ])
    suggestion_recipe = create(:setup_recipe, ecosystem: "go", consumer_repo: suggestion.repository_full_name,
      upstream_packages: [ library.name ])
    stub_github_access(@user, repositories: [ @producer, consumer.repository ])

    get library_path(library)

    assert_response :success
    assert_select "#shared-setup-recipes", I18n.t("libraries.setup_recipes.heading")
    assert_select "a[href=?]", setup_recipe_path(consumer_recipe)
    assert_select "a[href=?]", setup_recipe_path(suggestion_recipe)
    assert_select ".badge--pass", text: I18n.t("setup_recipes.shared.verified_badge")
    assert_includes response.body, "github.com/spf13/cobra"
    assert_includes response.body, consumer_recipe.green_tests.first
    assert_includes response.body, I18n.t("setup_recipes.shared.pass_count", count: consumer_recipe.base_pass_count)
    assert_select "section[aria-labelledby=native-ci]"
  end

  test "a package page omits verified recipe badges when no recipes match and omits Native CI for PHP" do
    stub_github_organization_membership(@user, @producer.owner, role: "member")
    library = create(:library, repository: @producer, ecosystem: "php", name: "acme/prices", manifest_path: "composer.json")
    consumer = create(:consumer, library:, lockfile: "composer.lock")
    stub_github_access(@user, repositories: [ @producer, consumer.repository ])

    get library_path(library)

    assert_response :success
    assert_select "#shared-setup-recipes", count: 0
    assert_select ".recipe-badge-link", count: 0
    assert_select "section[aria-labelledby=native-ci]", count: 0
  end
end
