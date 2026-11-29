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
      assert_no_enqueued_jobs(only: DiscoveryJob) { push("refs/heads/feature") }
    end
  end

  private

  def push(ref)
    GitHub::Webhooks::PushHandler.handle(ref:, installation: { id: @repository.github_installation.github_id }, repository: { id: @repository.github_id })
  end
end
