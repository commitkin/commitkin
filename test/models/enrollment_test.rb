require "test_helper"

class EnrollmentTest < ActiveSupport::TestCase
  test "a repository transferred after authorization cannot start an enrollment under its new owner" do
    producer = repositories(:one)
    app = create(:repository)
    stale = Repository.find(app.id)
    Repository.upsert_from_payload!({ id: app.github_id, name: app.name, private: true }, create(:github_installation))
    stub_request(:get, "https://api.github.com/repos/#{producer.full_name}").to_return_json(body: {
      id: producer.github_id, visibility: "public", name: producer.name, full_name: producer.full_name,
      owner: { id: producer.github_installation.account.github_id, login: producer.owner, type: "Organization" }
    })
    assert_no_difference "Enrollment.count" do
      assert_raises(ActiveRecord::RecordNotFound) do
        Enrollment.request!(stale, producer.full_name, by: users(:one), lockfile: "Gemfile.lock", allow_forks: false)
      end
    end
  end

  test "a second app cannot claim or disconnect an invitation already accepted by a sibling app" do
    producer = repositories(:one)
    library = create(:library, repository: producer)
    app = create(:repository, private: true)
    sibling = create(:repository, github_installation: app.github_installation)
    owner = app.github_installation.account
    stub_request(:get, "https://api.github.com/users/#{owner.login}").to_return_json(body: { id: owner.github_id, login: owner.login, type: "Organization" })
    invitation = Enrollment.invite!(library, owner.login, by: users(:one))
    stale = Enrollment.find(invitation.id)
    invitation.approve_consumer!(app, by: users(:two), lockfile: "Gemfile.lock", allow_forks: false)

    assert_raises(ActiveRecord::RecordNotFound) { stale.disconnect!(sibling) }
    assert_raises(ActiveRecord::RecordNotFound) do
      stale.approve_consumer!(sibling, by: users(:two), lockfile: "other/Gemfile.lock", allow_forks: true)
    end
    assert_equal app, invitation.reload.app
    assert_equal "Gemfile.lock", invitation.lockfile
    assert_not invitation.allow_forks?
    assert invitation.active?
  end

  test "an enrollment is active only while both sides still match what was approved" do
    enrollment = create(:enrollment, producer: repositories(:one), app: create(:repository, private: true))
    assert enrollment.active?

    {
      "the producer turns private" => -> { enrollment.producer.update!(private: true) },
      "the producer is archived" => -> { enrollment.producer.update!(archived: true) },
      "the app is archived" => -> { enrollment.app.update!(archived: true) },
      "the app's visibility no longer matches consent" => -> { enrollment.app.update!(private: false) },
      "the app's installation is suspended" => -> { enrollment.app.github_installation.update!(suspended_at: Time.current) },
      "the app moves to another owner" => -> { enrollment.app.update!(github_installation: create(:github_installation)) },
      "the producer has not approved" => -> { enrollment.update!(producer_approved_at: nil) }
    }.each do |change, apply|
      Enrollment.transaction do
        apply.call
        assert_not enrollment.reload.active?, change
        raise ActiveRecord::Rollback
      end
      assert enrollment.reload.active?
    end
  end

  test "a malformed or non-public target is reported as an input error" do
    library = create(:library, repository: repositories(:one))
    stub_request(:get, "https://api.github.com/repos/someone/private-app").to_return_json(body: { message: "Not Found" }, status: 404)

    [ "not a target!", "someone/private-app" ].each do |target|
      error = assert_raises(ActiveRecord::RecordInvalid) { Enrollment.invite!(library, target, by: users(:one)) }
      assert error.record.errors.added?(:base, :target_unavailable)
    end
  end

  test "the default lockfile follows the producer's package ecosystem" do
    assert_equal "Gemfile.lock", build(:enrollment).default_lockfile

    create(:library, repository: repositories(:one), ecosystem: "npm", manifest_path: "package.json")
    assert_equal "package-lock.json", build(:enrollment, producer: repositories(:one)).default_lockfile
  end

  test "a lockfile consented before the package was registered does not block later updates" do
    enrollment = create(:enrollment, lockfile: "Gemfile.lock")
    create(:library, repository: enrollment.producer, ecosystem: "npm", manifest_path: "package.json")
    enrollment.reload

    assert enrollment.update(producer_name: "renamed")
    enrollment.lockfile = "app/Gemfile.lock"
    assert_not enrollment.valid?
  end

  test "a consumer can only use the lockfile its app consented to" do
    enrollment = create(:enrollment, producer: repositories(:one), app: create(:repository), lockfile: "Gemfile.lock")
    library = create(:library, repository: enrollment.producer)

    assert_raises(ActiveRecord::InvalidForeignKey) do
      Consumer.insert!({ library_id: library.id, repository_id: enrollment.app.id, enrollment_id: enrollment.id,
        lockfile: "other/Gemfile.lock", locked_version: "1.0", direct: true })
    end
  end
end
