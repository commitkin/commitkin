require "test_helper"

class EnrollmentsHelperTest < ActionView::TestCase
  setup { @producer = repositories(:one) }

  test "a public app is named, a private app shows only its owner" do
    public_app = create(:enrollment, producer: @producer, app: create(:repository, private: false))
    private_app = create(:enrollment, producer: @producer, app: create(:repository, private: true))

    assert_equal public_app.app.full_name, enrollment_app_label(public_app)
    assert_equal t("enrollments.labels.private_app", owner: private_app.consumer_account.login), enrollment_app_label(private_app)
    assert_not_includes enrollment_app_label(private_app), private_app.app.name
  end

  test "an unanswered owner invitation names the invited owner" do
    invitation = create(:enrollment, producer: @producer, app: nil, consumer_github_id: nil, consumer_account: create(:github_account),
      consumer_approved_at: nil, consented_visibility: nil, lockfile: nil)

    assert_equal t("enrollments.labels.invited", owner: invitation.consumer_account.login), enrollment_app_label(invitation)
  end
end
