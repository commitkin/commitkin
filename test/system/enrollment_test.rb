require "application_system_test_case"

class EnrollmentTest < ApplicationSystemTestCase
  setup do
    @maintainer = users(:one)
    @producer = repositories(:one)
    @library = create(:library, repository: @producer, name: "billing")
    @owner = users(:two)
    @app = create(:repository, private: true, github_installation: personal_installation(@owner))
    stub_github_access(@maintainer, repositories: [ @producer ])
    stub_github_access(@owner, repositories: [ @app ])
    stub_github_organization_membership(@maintainer, @producer.owner, role: "admin")
    stub_request(:get, "https://api.github.com/users/#{@app.owner}").to_return_json(body: { id: @owner.github_id, login: @app.owner, type: "User" })
  end

  test "a package maintainer invites an owner, who picks a private app, and either side can disconnect" do
    sign_in_via_github(@maintainer)
    visit library_path(@library)
    click_link I18n.t("libraries.show.invite")
    fill_in I18n.t("enrollments.new.producer.target"), with: @app.owner
    click_button I18n.t("enrollments.new.producer.submit")
    assert_text I18n.t("enrollments.show.app_waiting")
    assert_field "share-link"
    invitation = Enrollment.sole

    using_session(:owner) do
      sign_in_via_github(@owner)
      visit enrollment_path(invitation)
      select @app.full_name, from: I18n.t("enrollments.show.app.app")
      fill_in Enrollment.human_attribute_name(:lockfile), with: "Gemfile.lock"
      check I18n.t("enrollments.form.forks")
      click_button I18n.t("enrollments.show.app.accept")
      assert_text I18n.t("enrollments.show.app_ready")
      assert_selector ".badge", text: I18n.t("enrollment_statuses.active")
      assert_no_field "share-link"
    end

    visit enrollment_path(invitation)
    assert_text @app.owner
    assert_no_text @app.name
    accept_confirm(I18n.t("enrollments.show.disconnect_confirm")) { click_button I18n.t("enrollments.show.disconnect") }
    assert_selector "[role='status']", text: I18n.t("enrollments.destroy.disconnected"), wait: 5
    assert_current_path enrollments_path
    assert_not Enrollment.exists?(invitation.id)
  end
end
