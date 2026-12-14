require "test_helper"

class EnrollmentsHelperTest < ActionView::TestCase
  test "a public app is named, a private app shows only its owner" do
    public_app = build(:enrollment, app: build(:repository, private: false))
    private_app = build(:enrollment, app: build(:repository, private: true))

    assert_equal public_app.app.full_name, enrollment_app_label(public_app)
    assert_equal t("enrollments.labels.private_app", owner: private_app.consumer_account.login), enrollment_app_label(private_app)
    assert_not_includes enrollment_app_label(private_app), private_app.app.name
  end

  test "an unanswered owner invitation names the invited owner" do
    invitation = build(:enrollment, :invitation)

    assert_equal t("enrollments.labels.invited", owner: invitation.consumer_account.login), enrollment_app_label(invitation)
  end

  test "the app maintainer's entry names their own private app" do
    enrollment = build(:enrollment, app: build(:repository, private: true))

    assert_equal t("enrollments.labels.entry", app: enrollment.app.full_name, package: enrollment.producer_full_name),
      enrollment_entry_label(enrollment, side: :app)
    assert_not_includes enrollment_entry_label(enrollment, side: :producer), enrollment.app.name
  end
end
