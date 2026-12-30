require "test_helper"
require_relative "../test_helpers/github_sign_in_test_helper"

class ErasuresControllerTest < ActionDispatch::IntegrationTest
  include GitHubSignInTestHelper

  setup do
    @user = users(:one)
    @installation = github_installations(:one)
    sign_in_as(@user)
    @session = Current.session
    stub_github_access(@user)
    stub_github_organization_membership(@user, @installation.account.login, role: "admin")
  end

  test "verification returns to account settings and only enables the authenticated identity" do
    previous = ActionController::Base.allow_forgery_protection
    ActionController::Base.allow_forgery_protection = true
    begin
      get account_path
      assert_response :success
      assert_select "form[action=?]", erasures_path, count: 0
      [ users(:two), @user ].each do |identity|
        fields = response.parsed_body.css("form[action='/auth/github'] input[name]").to_h { |field| [ field["name"], field["value"] ] }
        with_github_sign_in(identity) do
          post "/auth/github", params: fields
          follow_redirect!
        end
        assert_redirected_to account_path
        assert_equal identity == @user, !!@session.reload.verified_for_erasure?
        follow_redirect!
      end
    ensure
      ActionController::Base.allow_forgery_protection = previous
    end
  end

  test "the verification redirect asks GitHub to display the account picker" do
    previous = ActionController::Base.allow_forgery_protection
    ActionController::Base.allow_forgery_protection = true
    get account_path
    fields = response.parsed_body.css("form[action='/auth/github'] input[name]").to_h { |field| [ field["name"], field["value"] ] }
    post "/auth/github", params: fields
    assert_response :redirect
    uri = URI(response.location)
    assert_equal "github.com", uri.host
    assert_equal "select_account", Rack::Utils.parse_query(uri.query).fetch("prompt")
  ensure
    ActionController::Base.allow_forgery_protection = previous
  end

  test "a denied verification callback returns to account settings without verifying the session" do
    previous = ActionController::Base.allow_forgery_protection
    ActionController::Base.allow_forgery_protection = true
    get account_path
    fields = response.parsed_body.css("form[action='/auth/github'] input[name]").to_h { |field| [ field["name"], field["value"] ] }
    assert_equal account_path, fields["origin"]

    post "/auth/github", params: fields
    assert_response :redirect
    state = Rack::Utils.parse_query(URI(response.location).query).fetch("state")

    get "/auth/github/callback", params: { error: "access_denied", state: }
    assert_equal "/auth/failure", URI(response.location).path

    follow_redirect!
    assert_redirected_to account_path
    assert_equal I18n.t("sessions.failure.verification"), flash[:alert]
    assert_not @session.reload.verified_for_erasure?
  ensure
    ActionController::Base.allow_forgery_protection = previous
  end

  test "personal deletion requires fresh verification and yields a private status receipt after sign-out" do
    post erasures_path, params: { scope: "personal" }
    assert User.exists?(@user.id)
    @session.update!(erasure_verified_at: 6.minutes.ago)
    post erasures_path, params: { scope: "personal" }
    assert User.exists?(@user.id)
    @session.update!(erasure_verified_at: Time.current)
    stub_request(:get, "https://api.github.com/users/#{@user.login}/installation").to_return(status: 404)
    post erasures_path, params: { scope: "personal" }
    assert_response :see_other
    assert_not User.exists?(@user.id)
    Rails.configuration.x.stub(:appsignal_frontend_key, "synthetic-browser-key") do
      follow_redirect!
      assert_select 'meta[name="appsignal"][content="synthetic-browser-key"][data-route="/erasures/:id"]'
    end
    assert_select "h1", "Deletion in progress"
    assert_equal "no-store", response.headers["Cache-Control"]
    get erasure_path(Erasure.sole.id)
    assert_response :not_found
  end

  test "only a current organization admin can delete the named installation; personal access remains" do
    @session.update!(erasure_verified_at: Time.current)
    target = @installation.signed_id(purpose: :erase_installation)
    stub_github_organization_membership(@user, @installation.account.login, role: "member")
    post erasures_path, params: { scope: "organization", target: }
    assert GitHubInstallation.exists?(@installation.id)
    stub_github_organization_membership(@user, @installation.account.login, role: "admin")
    post erasures_path, params: { scope: "organization", target: }
    assert_not GitHubInstallation.exists?(@installation.id)
    assert_nil @session.reload.erasure_verified_at
    assert User.exists?(@user.id)
    assert_nil Erasure.sole.grant_token
  end
end
