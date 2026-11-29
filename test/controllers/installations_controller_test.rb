require "test_helper"

class InstallationsControllerTest < ActionDispatch::IntegrationTest
  setup do
    @user = users(:one)
    @installation = github_installations(:one)
    stub_github_access(@user)
  end

  test "requires login" do
    get installations_path

    assert_redirected_to login_path
  end

  test "an organization admin sees the installations GitHub reports and can register a library" do
    stub_github_organization_membership(@user, @installation.account.login, role: "admin")
    sign_in_as @user

    get installations_path

    assert_response :success
    assert_select "h2", text: @installation.account.login
    assert_select "option", text: repositories(:one).name
  end

  test "an organization member sees the installation without administrator forms" do
    stub_github_organization_membership(@user, @installation.account.login, role: "member")
    sign_in_as @user

    get installations_path

    assert_response :success
    assert_select "h2", text: @installation.account.login
    assert_select "form[action=?]", libraries_path, count: 0
  end

  test "a revoked GitHub token signs the user out and returns them here after signing in" do
    stub_request(:get, "https://api.github.com/user/installations").with(query: { per_page: "100" })
      .to_return_json(body: { message: "Bad credentials" }, status: 401)
    sign_in_as @user

    get installations_path

    assert_redirected_to login_path
    assert_nil @user.reload.github_access_token
    assert_empty @user.sessions
  end
end
