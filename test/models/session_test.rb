require "test_helper"

class SessionTest < ActiveSupport::TestCase
  setup do
    @user = users(:one)
    @session = create(:session, user: @user, erasure_verified_at: Time.current)
  end

  test "revoking a session prevents an in-flight personal deletion" do
    @user.sessions.find(@session.id).destroy!

    assert_raises(Session::Expired) { @session.erase_personal_account!(nil) }
    assert User.exists?(@user.id)
  end

  test "personal deletion rechecks the stored verification time" do
    @user.sessions.find(@session.id).update!(erasure_verified_at: 6.minutes.ago)

    assert_raises(User::Access::Denied) { @session.erase_personal_account!(nil) }
    assert User.exists?(@user.id)
  end

  test "a change of installation owner stops organization deletion" do
    installation = github_installations(:one)
    GitHubInstallation.find(installation.id).update!(account: create(:github_account))

    assert_raises(Erasure::Pending) { @session.erase_organization!(installation) }
    assert @session.reload.verified_for_erasure?
  end
end
