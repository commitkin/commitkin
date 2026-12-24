require "test_helper"

class RepositorySyncJobTest < ActiveJob::TestCase
  test "syncs the installation's repositories" do
    installation = github_installations(:one)

    assert_called(installation, :sync_repositories) { RepositorySyncJob.perform_now(installation) }
  end

  test "retries the same installation when GitHub rate limits synchronization" do
    installation = github_installations(:one)
    installation.stub(:sync_repositories, -> { raise Octokit::TooManyRequests }) do
      assert_enqueued_with(job: RepositorySyncJob, args: [ installation ]) { RepositorySyncJob.perform_now(installation) }
    end
  end
end
