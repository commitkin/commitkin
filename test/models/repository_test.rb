require "test_helper"

class RepositoryTest < ActiveSupport::TestCase
  def setup
    @installation = github_installations(:one)
  end

  test "refreshing open checks schedules one for each open pull request on the default branch" do
    repository = repositories(:one)
    library = create(:library, repository:)
    stub_github_installation_token(@installation)
    stub_request(:get, "https://api.github.com/repos/#{repository.full_name}/pulls")
      .with(query: { state: "open", base: repository.default_branch, per_page: "100" })
      .to_return_json(body: [ { number: 3 }, { number: 5 } ])

    repository.refresh_open_checks

    assert_enqueued_with(job: PullRequestCheckJob, args: [ library, 3 ])
    assert_enqueued_with(job: PullRequestCheckJob, args: [ library, 5 ])
  end

  test "upsert_from_payload creates repository" do
    repository_payload = {
      id: 777,
      name: "test-repo-777",
      private: false
    }

    assert_difference "Repository.count", 1 do
      Repository.upsert_from_payload!(repository_payload, @installation)
    end

    repository = Repository.find_by(github_id: 777)
    assert_equal "test-repo-777", repository.name
    assert_equal "commitkin-dev/test-repo-777", repository.full_name
    assert_equal false, repository.private
    assert_equal @installation, repository.github_installation
  end


  test "active scope excludes archived repositories" do
    active_repo = repositories(:one)
    archived_repo = repositories(:two)
    archived_repo.update!(archived: true)

    active_ids = Repository.active.pluck(:id)
    assert_includes active_ids, active_repo.id
    assert_not_includes active_ids, archived_repo.id
  end

  test "upsert_from_payload updates existing repository" do
    repository = create(
      :repository,
      github_id: 666,
      name: "old-name",
      private: true,
      github_installation: @installation
    )

    repository_payload = {
      id: 666,
      name: "new-name",
      private: false
    }

    assert_no_difference "Repository.count" do
      Repository.upsert_from_payload!(repository_payload, @installation)
    end

    repository.reload
    assert_equal "new-name", repository.name
    assert_equal "commitkin-dev/new-name", repository.full_name
    assert_equal false, repository.private
  end

  test "visibility checks are cached for pages and fresh for writes" do
    repo = repositories(:one)
    stub_github_installation_token(@installation)
    lookup = stub_request(:get, "https://api.github.com/repos/#{repo.full_name}")
      .to_return_json(body: { id: repo.github_id, owner: { id: @installation.account.github_id }, archived: false, visibility: "public" })

    with_memory_cache do
      2.times { assert repo.github_visibility_matches? }
      assert_requested lookup, times: 1

      assert repo.github_visibility_matches?(fresh: true)
      assert_requested lookup, times: 2
    end
  end

  test "a repository GitHub no longer shows as public does not match" do
    repo = repositories(:one)
    stub_github_installation_token(@installation)
    stub_request(:get, "https://api.github.com/repos/#{repo.full_name}").to_return_json(body: { message: "Not Found" }, status: 404)

    assert_not repo.github_visibility_matches?
  end
end
