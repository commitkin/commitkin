require "test_helper"

class ErrorPagesTest < ActionDispatch::IntegrationTest
  OLD_BROWSER = { "User-Agent" => "Mozilla/5.0 (Windows NT 10.0) AppleWebKit/537.36 Chrome/110.0.0.0 Safari/537.36" }

  setup do
    @settings = Rails.application.env_config.slice("action_dispatch.show_detailed_exceptions", "action_dispatch.show_exceptions")
    Rails.application.env_config.merge!("action_dispatch.show_detailed_exceptions" => false, "action_dispatch.show_exceptions" => :all)
  end

  teardown { Rails.application.env_config.merge!(@settings) }

  test "missing routes render without looking up a signed-in visitor or loading integrations" do
    sign_in_as users(:one)
    Rails.configuration.x.stub(:appsignal_frontend_key, "private-monitoring-key") do
      assert_no_queries do
        assert_no_error_reported { get "/private-route?token=secret-token" }
      end
    end

    assert_error_page 404, :not_found
    assert_no_match(/private-route|secret-token|private-monitoring-key|RoutingError/, response.body)
  end

  test "missing and inaccessible records reveal the same page as a missing route" do
    get "/missing"
    missing = response.body
    sign_in_as users(:one)
    stub_github_access
    private_library = create(:library, repository: repositories(:two))

    [ SecureRandom.uuid, private_library.id ].each do |id|
      get library_path(id)
      assert_response :not_found
      assert_equal missing, response.body
    end
  end

  test "authentication and admin checks still redirect and prevent writes" do
    get libraries_path
    assert_redirected_to new_session_path

    user = users(:one)
    sign_in_as user
    repository = repositories(:one)
    stub_github_access(user)
    stub_github_organization_membership(user, repository.owner)
    assert_no_difference "Library.count" do
      post libraries_path, params: { library: { repository_id: repository.id, name: "denied" } }
    end
    assert_redirected_to libraries_path, status: :see_other
    assert_equal I18n.t("access.denied"), flash[:alert]
  end

  test "unknown findings use the error page only for HTML" do
    get finding_path("unknown")
    assert_error_page 404, :not_found

    get finding_path("unknown"), as: :json
    assert_response :not_found
    assert_empty response.body
  end

  test "malformed query and body parameters do not get reparsed by the error renderer" do
    get "/why?private=one&private%5Bkey%5D=secret-value"
    assert_error_page 400, :bad_request
    assert_not_includes response.body, "secret-value"

    get "/why?invalid=%FF"
    assert_error_page 400, :bad_request

    post analytics_events_path, params: '{"private":', headers: { "Content-Type" => "application/json", "Accept" => "text/html" }
    assert_error_page 400, :bad_request
    assert_not_includes response.body, "private"
  end

  test "a required parameter missing from a form returns a bad request" do
    sign_in_as users(:one)
    post libraries_path
    assert_error_page 400, :bad_request
  end

  test "only the browser check shows upgrade advice" do
    get why_path, headers: OLD_BROWSER
    assert_error_page 406, :unsupported_browser
    assert_select "main a", false

    AnalyticsCounter.stub(:referrer_category, ->(*) { raise ActionController::UnknownFormat }) do
      get root_path
      assert_response :not_acceptable
      assert_empty response.body
    end
  end

  test "an invalid authenticity token renders a rejected change" do
    ActionController::Base.with(allow_forgery_protection: true) do
      post analytics_events_path
      assert_error_page 422, :rejected
    end
  end

  test "wildcard requests get the dynamic server error and unsupported formats keep Rails' HTML fallback" do
    AnalyticsCounter.stub(:referrer_category, ->(*) { raise "internal failure" }) do
      get root_path, headers: { "Accept" => "*/*" }
      assert_error_page 500, :internal_error
    end

    get "/missing", headers: { "Accept" => "text/plain" }
    assert_error_page 404, :not_found
  end

  test "a failed uptime check reports the original failure once without the success label" do
    host! PublicHosts::MARKETING
    error = RuntimeError.new("private failure")
    reports = capture_error_reports do
      assert_not_called(Appsignal, :set_action) do
        AnalyticsCounter.stub(:referrer_category, ->(*) { raise error }) do
          get root_path, headers: { "User-Agent" => "AppSignalBot/1.0 (+https://appsignal.com)" }
        end
      end
    end
    assert_equal [ error ], reports.map(&:error)
    assert_not reports.first.handled?
    assert_instance_of HomeController, request.controller_instance
    assert_error_page 500, :internal_error
    assert_no_match(/private failure|RuntimeError|backtrace/, response.body)
  end

  test "rendering failures report both errors and explicitly serve the emergency file" do
    reports = capture_error_reports do
      ErrorsController.stub(:render, ->(*) { raise IOError, "private template failure" }) do
        AnalyticsCounter.stub(:referrer_category, ->(*) { raise "original error" }) { get root_path }
      end
    end
    assert_equal [ "original error", "private template failure" ], reports.map { it.error.message }
    assert_equal [ false, true ], reports.map(&:handled?)
    assert_emergency_page
  end

  test "a rendering failure on the browser check also serves the emergency file" do
    ErrorsController.stub(:render, ->(*) { raise IOError }) do
      assert_error_reported(IOError) { get why_path, headers: OLD_BROWSER }
    end
    assert_emergency_page
  end

  test "HEAD keeps the error status with an empty body" do
    head "/missing"
    assert_response :not_found
    assert_empty response.body

    head why_path, headers: OLD_BROWSER
    assert_response :not_acceptable
    assert_empty response.body

    AnalyticsCounter.stub(:referrer_category, ->(*) { raise "internal failure" }) { head root_path }
    assert_response :internal_server_error
    assert_empty response.body
  end

  test "JSON requests keep the standard Rails response and machine endpoints keep their own responses" do
    get "/missing.json"
    assert_json_error 404, "Not Found"
    get why_path, as: :json
    assert_json_error 406, "Not Acceptable"
    post analytics_events_path, params: "{", headers: { "Content-Type" => "application/json", "Accept" => "application/json" }
    assert_json_error 400, "Bad Request"
    AnalyticsCounter.stub(:referrer_category, ->(*) { raise "private failure" }) { get root_path, as: :json }
    assert_json_error 500, "Internal Server Error"

    post "/webhooks/github", as: :json
    assert_response :unauthorized
    assert_empty response.body
  end

  private

  def assert_error_page(status, reason)
    assert_response status
    assert_equal "text/html", response.media_type
    title = I18n.t("errors.show.#{reason}.title")
    assert_select "title", "#{title} · #{I18n.t("layouts.app_name")}"
    assert_select "meta[name=robots][content=noindex]"
    assert_select 'link[rel=stylesheet][href^="/assets/errors-"]'
    assert_select 'svg[aria-label=?] use[href^="/assets/icons/brand/commitkin-"]', I18n.t("layouts.app_name"), 2
    assert_select "script, style, [style], meta[name=appsignal], meta[name=csrf-token]", false
    assert_select "main h1", title
    assert_select "main .error-page__status", I18n.t("errors.show.status", status:)
    assert_select "main .error-page__message", I18n.t("errors.show.#{reason}.message")
    assert_select "main a[href=?]", root_path unless status == 406
    policy = response.headers.fetch("Content-Security-Policy")
    assert_includes policy, "style-src 'self' 'nonce-"
    assert_includes policy, "frame-ancestors 'none'"
    assert_not_includes policy, "unsafe-inline"
  end

  def assert_emergency_page
    assert_response :internal_server_error
    assert_equal "text/html", response.media_type
    assert_equal Rails.public_path.join("500.html").read, response.body
    assert_select "script, style, [style], link, img", false
    assert_includes response.headers.fetch("Content-Security-Policy"), "default-src 'self'"
  end

  def assert_json_error(status, message)
    assert_response status
    assert_equal "application/json", response.media_type
    assert_equal({ "status" => status, "error" => message }, response.parsed_body)
  end
end
