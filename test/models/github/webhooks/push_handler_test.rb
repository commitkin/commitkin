require "test_helper"

class GitHub::Webhooks::PushHandlerTest < ActiveJob::TestCase
  setup { @repository = repositories(:one) }

  test "a push to the default branch rescans lockfiles and refreshes open checks" do
    assert_called_on_instance_of(Repository, :refresh_open_checks) do
      assert_enqueued_with(job: DiscoveryJob, args: [ @repository ]) { push("refs/heads/#{@repository.default_branch}") }
    end
  end

  test "a push to another branch is ignored" do
    assert_not_called_on_instance_of(Repository, :refresh_open_checks) do
      assert_no_enqueued_jobs { push("refs/heads/feature", default_branch: @repository.default_branch) }
    end
  end

  test "a push to a newly reported default branch scans the repository after confirming the change" do
    @repository.update!(default_branch: "master")
    stub_github_installation_token(@repository.github_installation)
    stub_request(:get, "https://api.github.com/repos/#{@repository.full_name}").to_return_json(body: { id: @repository.github_id, default_branch: "main" })
    assert_enqueued_with(job: DiscoveryJob, args: [ @repository ]) do
      push("refs/heads/main", default_branch: "main")
    end
    assert_equal "main", @repository.reload.default_branch
  end

  test "a delayed push cannot restore an obsolete default branch" do
    @repository.update!(default_branch: "main")
    stub_github_installation_token(@repository.github_installation)
    stub_request(:get, "https://api.github.com/repos/#{@repository.full_name}").to_return_json(body: { id: @repository.github_id, default_branch: "main" })
    assert_no_enqueued_jobs { push("refs/heads/master", default_branch: "master") }
    assert_equal "main", @repository.reload.default_branch
  end

  test "a push to the former default branch is ignored even when the cached name still matches" do
    @repository.update!(default_branch: "master")
    assert_no_enqueued_jobs { push("refs/heads/master", default_branch: "main") }
  end

  private

  def push(ref, **metadata)
    GitHub::Webhooks::PushHandler.handle(ref:, installation: { id: @repository.github_installation.github_id }, repository: { id: @repository.github_id, **metadata })
  end
end
