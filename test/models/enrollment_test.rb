require "test_helper"

class EnrollmentTest < ActiveSupport::TestCase
  test "a repository transferred after authorization cannot start an enrollment under its new owner" do
    producer = repositories(:one)
    app = create(:repository)
    stale = Repository.find(app.id)
    Repository.upsert_from_webhook!({ id: app.github_id, node_id: app.node_id, name: app.name, private: true }, create(:github_installation))
    stub_request(:get, "https://api.github.com/repos/#{producer.full_name}").to_return_json(body: {
      id: producer.github_id, visibility: "public", full_name: producer.full_name, owner: { id: producer.github_installation.account.github_id }
    })
    assert_no_difference "Enrollment.count" do
      assert_raises(ActiveRecord::RecordNotFound) do
        Enrollment.request!(stale, producer.full_name, lockfile: "Gemfile.lock", allow_forks: false)
      end
    end
  end

  test "a second app cannot claim or disconnect an invitation already accepted by a sibling app" do
    producer = repositories(:one)
    library = create(:library, repository: producer)
    app = create(:repository, private: true)
    sibling = create(:repository, github_installation: app.github_installation)
    owner = app.github_installation.account
    stub_request(:get, "https://api.github.com/users/#{owner.login}").to_return_json(body: { id: owner.github_id, login: owner.login })
    invitation = Enrollment.invite!(library, owner.login)
    stale = Enrollment.find(invitation.id)
    invitation.approve_consumer!(app, lockfile: "Gemfile.lock", allow_forks: false)

    assert_raises(ActiveRecord::RecordNotFound) { stale.disconnect!(sibling) }
    assert_raises(ActiveRecord::RecordNotFound) do
      stale.approve_consumer!(sibling, lockfile: "other/Gemfile.lock", allow_forks: true)
    end
    assert_equal app, invitation.reload.app
    assert_equal "Gemfile.lock", invitation.lockfile
    assert_not invitation.allow_forks?
    assert invitation.active?
  end
end
