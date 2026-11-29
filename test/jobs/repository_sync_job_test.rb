require "test_helper"

class RepositorySyncJobTest < ActiveJob::TestCase
  test "syncs the installation's repositories" do
    installation = github_installations(:one)

    assert_called(installation, :sync_repositories) { RepositorySyncJob.perform_now(installation) }
  end
end
