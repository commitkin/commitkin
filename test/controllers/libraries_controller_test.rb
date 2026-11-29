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
  end

  test "the index lists visible gems with their coverage and latest verdict" do
    stub_github_access(@user)
    library = create(:library, repository: @producer, name: "billing")
    create(:consumer, :enabled, library:, repository: create(:repository, github_installation: @producer.github_installation))
    create(:comparison, library:, status: "completed", completed_at: Time.current, conclusion: "failure")

    get libraries_path

    assert_select "a[href=?]", library_path(library), text: "billing"
    assert_select "td", text: I18n.t("libraries.index.coverage", verified: 1, found: 1)
    assert_select ".badge--fail", I18n.t("checks.conclusions.failure")
  end

  test "an invalid gem re-renders the form with inline errors" do
    stub_github_access(@user)
    stub_github_organization_membership(@user, @producer.owner, role: "admin")

    post libraries_path, params: { library: { repository_id: @producer.id, name: "billing", gemspec_path: "not a gemspec" } }

    assert_response :unprocessable_content
    assert_select "input#library_gemspec_path[aria-invalid=true]"
    assert_select "#library_gemspec_path_error"
  end

  test "registering a repository that already has a gem leaves the existing gem in place" do
    stub_github_access(@user)
    stub_github_organization_membership(@user, @producer.owner, role: "admin")
    library = create(:library, repository: @producer, name: "billing")

    post libraries_path, params: { library: { repository_id: @producer.id, name: "other", gemspec_path: "other.gemspec" } }

    assert_response :not_found
    assert_equal "billing", library.reload.name
  end

  test "a gem in an invisible repository is not found" do
    stub_github_access(@user)

    get library_path(create(:library, repository: repositories(:two)))

    assert_response :not_found
  end

  test "a member sees the gem without the invite action" do
    stub_github_access(@user)
    stub_github_organization_membership(@user, @producer.owner, role: "member")
    library = create(:library, repository: @producer)

    get library_path(library)

    assert_response :success
    assert_select "a[href=?]", new_enrollment_path(library_id: library.id), count: 0
  end
end
