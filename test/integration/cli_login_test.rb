require "test_helper"

class CLILoginTest < ActionDispatch::IntegrationTest
  setup do
    @user = users(:one)
    sign_in_as @user
  end

  test "authorization returns one device credential" do
    codes = start_login
    assert_match(/\A[A-Z]{4}-[A-Z]{4}\z/, codes["user_code"])
    assert_equal cli_login_url, codes["verification_uri"]
    assert_equal 600, codes["expires_in"]
    assert_equal 5, codes["interval"]
    assert_equal "authorization_pending", poll(codes)["error"]
    get cli_login_path
    assert_response :success
    assert_select ".site-header", count: 0
    assert_select ".site-footer", count: 0
    assert_select "a.auth-shell__home[href=?]", libraries_path
    assert_select "section#cli-login.auth-card"
    proof = review(codes)
    post cli_login_path, params: { cli_approval: proof, decision: "approve" }
    assert_response :success
    assert_select ".site-header", count: 0
    assert_select "section#cli-login.auth-card"
    assert_no_match(/commitkin_cli_/, response.body)
    post cli_login_path, params: { cli_approval: proof, decision: "deny" }
    assert_response :unprocessable_content
    result = poll(codes)
    assert_response :success
    token = result.fetch("access_token")
    assert_equal @user.login, result["login"]
    assert_equal "expired_token", poll(codes)["error"]
    assert_equal 1, @user.cli_sessions.count

    repo = repositories(:one)
    create(:library, repository: repo)
    stub_github_access(@user, repositories: [ repo ])
    get "/api/cli/consumers", params: { producer: repo.full_name }, headers: bearer(token)
    assert_response :success
    stub_github_access(@user, repositories: [])
    get "/api/cli/consumers", params: { producer: repo.full_name }, headers: bearer(token)
    assert_response :not_found
    get "/api/cli/session", headers: bearer(token)
    assert_equal @user.login, response.parsed_body["login"]
    delete "/api/cli/session", headers: bearer(token)
    assert_response :no_content
    get "/api/cli/session", headers: bearer(token)
    assert_response :unauthorized
  end

  test "manual tokens cannot authenticate CLI requests" do
    token = "commitkin_#{SecureRandom.hex(32)}"
    %w[session consumers investigations].each do |endpoint|
      get "/api/cli/#{endpoint}", headers: bearer(token)
      assert_response :unauthorized
      assert_equal "no-store", response.headers["Cache-Control"]
    end
    delete "/api/cli/session", headers: bearer(token)
    assert_response :unauthorized
  end

  test "approval is bound to the reviewing browser session and can be denied" do
    codes = start_login
    proof = review(codes)
    sign_in_as users(:two)
    post cli_login_path, params: { cli_approval: proof, decision: "approve" }
    assert_response :unprocessable_content
    assert_equal "authorization_pending", poll(codes)["error"]
    post cli_login_path, params: { cli_approval: review(codes), decision: "deny" }
    assert_response :success
    assert_equal "access_denied", poll(codes)["error"]
    post review_cli_login_path, params: { user_code: codes["user_code"] }
    assert_response :unprocessable_content
    assert_empty CLISession.all
  end

  test "expired and invalid codes cannot be used" do
    codes = start_login
    proof = review(codes)
    travel 11.minutes
    post cli_login_path, params: { cli_approval: proof, decision: "approve" }
    assert_response :unprocessable_content
    assert_equal "expired_token", poll(codes)["error"]
    post review_cli_login_path, params: { user_code: "NOT-A-CODE" }
    assert_response :unprocessable_content
    post "/api/cli/device/code", params: { device_name: "<invalid>" }, as: :json
    assert_response :bad_request
    post "/api/cli/device/token", params: { device_code: [ "bad" ] }, as: :json
    assert_response :bad_request
  end

  test "only the owner can revoke a device and signing out of the browser leaves other devices active" do
    first = @user.cli_sessions.issue!(device_name: "Laptop")
    second = @user.cli_sessions.issue!(device_name: "Desktop")
    device = CLISession.for_token(first)
    sign_in_as users(:two)
    delete cli_device_path(device)
    assert_response :not_found
    sign_in_as @user
    delete cli_device_path(device)
    assert_redirected_to cli_path(anchor: "cli-devices")
    delete session_path
    assert_nil CLISession.for_token(first)
    assert_equal @user, CLISession.for_token(second).user
  end

  test "failed GitHub refresh requires sign-in again without discarding the device" do
    token = @user.cli_sessions.issue!(device_name: "Laptop")
    @user.update!(github_refresh_token: "ghr_bad", github_token_expires_at: 1.hour.ago)
    stub_github_token_refresh_failure

    get "/api/cli/session", headers: bearer(token)
    assert_response :forbidden
    assert_equal "github_authorization_expired", response.parsed_body.fetch("error")
    get cli_login_path
    assert_redirected_to new_session_path
    assert_equal cli_login_url, session[:return_to_after_authenticating]
    @user.reload.update!(github_access_token: "gho_restored")
    get "/api/cli/session", headers: bearer(token)
    assert_response :success
  end

  test "lost GitHub access during approval returns to code entry after reauthentication" do
    codes = start_login
    proof = review(codes)
    @user.forget_github_tokens!
    post cli_login_path, params: { cli_approval: proof, decision: "approve" }
    assert_redirected_to new_session_path
    assert_equal cli_login_url, session[:return_to_after_authenticating]
    assert_equal "authorization_pending", poll(codes)["error"]
  end

  test "only the owner can cancel an approved request before redemption" do
    codes = start_login
    post cli_login_path, params: { cli_approval: review(codes), decision: "approve" }
    approval = @user.cli_device_authorizations.sole
    sign_in_as users(:two)
    get cli_path
    assert_select "#cli-devices strong", count: 0
    delete cli_device_path(approval)
    assert_response :not_found

    sign_in_as @user
    delete cli_device_path(approval)
    assert_redirected_to cli_path(anchor: "cli-devices")
    assert_equal "expired_token", poll(codes)["error"]
    assert_empty @user.cli_sessions
  end

  test "expired approvals disappear from the device list" do
    freeze_time
    codes = start_login
    post cli_login_path, params: { cli_approval: review(codes), decision: "approve" }
    get cli_path
    assert_select "#cli-devices strong", "Laptop"
    travel codes.fetch("expires_in").seconds
    get cli_path
    assert_select "#cli-devices strong", count: 0
    assert_equal "expired_token", poll(codes)["error"]
  end

  test "rate limits device creation and guesses" do
    cache = ActiveSupport::Cache::MemoryStore.new
    Rails.cache.stub(:increment, cache.method(:increment)) do
      10.times { start_login }
      post "/api/cli/device/code", params: { device_name: "Laptop" }, as: :json
      assert_response :too_many_requests
      11.times { post review_cli_login_path, params: { user_code: "INVALID" } }
      assert_response :too_many_requests
    end
  end

  private

  def start_login
    post "/api/cli/device/code", params: { device_name: "Laptop" }, as: :json
    assert_response :success
    assert_equal "no-store", response.headers["Cache-Control"]
    response.parsed_body
  end

  def review(codes)
    post review_cli_login_path, params: { user_code: codes.fetch("user_code").downcase.delete("-") }
    assert_response :success
    assert_select ".site-header", count: 0
    assert_select "section#cli-login.auth-card strong", text: "Laptop"
    css_select("#cli_approval").first["value"]
  end

  def poll(codes)
    post "/api/cli/device/token", params: { device_code: codes.fetch("device_code") }, as: :json
    assert_equal "no-store", response.headers["Cache-Control"]
    response.parsed_body
  end

  def bearer(token)
    { "Authorization" => "Bearer #{token}" }
  end
end
