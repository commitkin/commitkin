require "test_helper"

class RepositoryTest < ActiveSupport::TestCase
  def setup
    @installation = github_installations(:one)
  end

  test "upsert_from_webhook creates repository" do
    repository_payload = {
      id: 777,
      node_id: "R_kgDOTest777",
      name: "test-repo-777",
      private: false
    }

    assert_difference "Repository.count", 1 do
      Repository.upsert_from_webhook!(repository_payload, @installation)
    end

    repository = Repository.find_by(github_id: 777)
    assert_equal "test-repo-777", repository.name
    assert_equal "commitkin-dev/test-repo-777", repository.full_name
    assert_equal false, repository.private
    assert_equal @installation, repository.github_installation
  end


  test "active scope excludes archived repositories" do
    active_repo = repositories(:one)
    archived_repo = create(:repository, github_installation: @installation, archived: true)

    active_ids = Repository.active.pluck(:id)
    assert_includes active_ids, active_repo.id
    assert_not_includes active_ids, archived_repo.id
  end

  test "archived scope includes only archived repositories" do
    active_repo = repositories(:one)
    archived_repo = create(:repository, github_installation: @installation, archived: true)

    archived_ids = Repository.archived.pluck(:id)
    assert_not_includes archived_ids, active_repo.id
    assert_includes archived_ids, archived_repo.id
  end

  test "upsert_from_webhook updates existing repository" do
    repository = create(
      :repository,
      github_id: 666,
      name: "old-name",
      private: true,
      github_installation: @installation
    )

    repository_payload = {
      id: 666,
      node_id: repository.node_id,
      name: "new-name",
      private: false
    }

    assert_no_difference "Repository.count" do
      Repository.upsert_from_webhook!(repository_payload, @installation)
    end

    repository.reload
    assert_equal "new-name", repository.name
    assert_equal "commitkin-dev/new-name", repository.full_name
    assert_equal false, repository.private
  end
end
