require "test_helper"

class EnrollmentsControllerTest < ActionDispatch::IntegrationTest
  setup do
    @user = users(:one)
    @producer = repositories(:one)
    sign_in_as @user
    stub_github_access(@user)
    stub_github_organization_membership(@user, @producer.owner, role: "admin")
  end

  test "the index separates apps testing your packages from your apps testing others" do
    producer_side = create(:enrollment, producer: @producer, app: create(:repository, private: true))
    app_side = create(:enrollment, producer: create(:repository), app: create(:repository, github_installation: @producer.github_installation))
    stub_github_access(@user, repositories: [ @producer, app_side.app ])

    get enrollments_path

    assert_select "#producer-enrollments ~ ul a[href=?]", enrollment_path(producer_side)
    assert_select "#producer-enrollments ~ ul", text: /#{I18n.t("enrollments.labels.private_app", owner: producer_side.consumer_account.login)}/
    assert_select "#app-enrollments ~ ul a[href=?]", enrollment_path(app_side)
  end

  test "the signed-in header uses the login initial when the user has no avatar" do
    @user.update!(avatar_url: nil)
    get enrollments_path

    assert_response :success
    assert_select "button[aria-controls=account-menu]", text: @user.login.first.upcase
    assert_select "header a[href=?]", cli_path, count: 2
    assert_select "header a[href=?]", Rails.configuration.x.docs_url, count: 2
  end

  test "an unavailable target re-renders the form with the reason" do
    create(:library, repository: @producer)
    stub_request(:get, "https://api.github.com/repos/someone/missing").to_return_json(body: { message: "Not Found" }, status: 404)

    post enrollments_path, params: { side: "producer", repository_id: @producer.id, target: "someone/missing" }

    assert_response :unprocessable_content
    assert_select ".form__errors", text: /#{I18n.t("activerecord.errors.models.enrollment.attributes.base.target_unavailable")}/
    assert_select "input[name=target][value=?]", "someone/missing"
  end

  test "the share link opens with installation guidance for someone who has no side yet" do
    enrollment = create(:enrollment, app: create(:repository))
    stub_github_access(@user, repositories: [])

    get enrollment_path(enrollment)

    assert_response :success
    assert_select ".empty-state h2", I18n.t("enrollments.show.install.title")
    assert_select "turbo-cable-stream-source", count: 0
    assert_select ".page-header .badge", count: 0
    assert_no_match enrollment.app.name, response.body
  end

  test "a non-admin member does not see producer enrollments on the index" do
    producer_side = create(:enrollment, producer: @producer, app: create(:repository, private: true))
    stub_github_organization_membership(@user, @producer.owner, role: "member")

    get enrollments_path

    assert_response :success
    assert_select "#producer-enrollments ~ ul a[href=?]", enrollment_path(producer_side), count: 0
    assert_not_includes response.body, producer_side.consumer_account.login
  end

  test "an app owner consenting to an npm package enters the lockfile path themselves" do
    library = create(:library, ecosystem: "npm", manifest_path: "package.json")
    enrollment = create(:enrollment, :invitation, producer: library.repository, consumer_account: @producer.github_installation.account)

    get enrollment_path(enrollment)

    assert_response :success
    assert_select "input[name=lockfile]:not([value])"
  end

  test "the package maintainer approves through the producer approval" do
    create(:library, repository: @producer)
    enrollment = create(:enrollment, producer: @producer, app: create(:repository), producer_approved_at: nil)

    post enrollment_producer_approval_path(enrollment)

    assert_redirected_to enrollment_path(enrollment)
    assert enrollment.reload.producer_approved?
    assert_equal @user, enrollment.producer_approved_by
  end

  test "an active enrollment surfaces matching verified setup recipes for public apps and active matches" do
    library = create(:library, repository: @producer)
    app = create(:repository, private: false)
    enrollment = create(:enrollment, producer: @producer, app:)
    create(:consumer, library:, repository: app, enrollment:)
    recipe = create(:setup_recipe, ecosystem: "ruby", consumer_repo: app.full_name,
      base_pass_count: 33, median_runtime_s: 9.4, green_tests: [ "spec/app_spec.rb" ],
      upstream_packages: [ library.name ])
    stub_github_access(@user, repositories: [ @producer, app ], installations: [ @producer.github_installation, app.github_installation ])
    stub_github_organization_membership(@user, app.owner, role: "admin")
    stub_github_installation_token(app.github_installation)
    stub_request(:get, "https://api.github.com/repos/#{app.full_name}").to_return_json(body: { private: false })

    get enrollment_path(enrollment)

    assert_response :success
    assert_select "a.recipe-badge-link[href=?]", setup_recipe_path(recipe), minimum: 1
    assert_includes response.body, "33 passing tests"
    assert_includes response.body, "spec/app_spec.rb"
  end

  test "cached admin status can display producer approval but cannot authorize it after demotion" do
    create(:library, repository: @producer)
    enrollment = create(:enrollment, producer: @producer, app: create(:repository, private: true), producer_approved_at: nil)

    with_demoted_admin do
      get enrollment_path(enrollment)
      assert_select "form[action=?]", enrollment_producer_approval_path(enrollment)

      post enrollment_producer_approval_path(enrollment)
      assert_response :not_found
      assert_not enrollment.reload.producer_approved?
    end
  end

  test "cached admin status cannot authorize disconnection after demotion" do
    enrollment = create(:enrollment, producer: @producer)

    with_demoted_admin do
      assert_no_difference "Enrollment.count" do
        delete enrollment_path(enrollment), params: { side: "producer" }
      end
      assert_response :not_found
    end
  end

  test "cached admin status cannot authorize app consent after demotion" do
    enrollment = create(:enrollment, :invitation, consumer_account: @producer.github_installation.account)

    with_demoted_admin do
      patch enrollment_consent_path(enrollment), params: { repository_id: @producer.id, lockfile: "Gemfile.lock", allow_forks: "0" }

      assert_response :not_found
      assert_not enrollment.reload.consumer_approved?
    end
  end

  private

  def with_demoted_admin
    with_memory_cache do
      assert @user.access.administrator?(@producer.github_installation)
      stub_github_organization_membership(@user, @producer.owner, role: "member")
      yield
    end
  end
end
