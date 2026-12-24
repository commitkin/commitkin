require "test_helper"

class DiscoveryJobTest < ActiveJob::TestCase
  test "scans the repository's lockfiles" do
    repository = repositories(:one)

    assert_called(repository, :scan_lockfiles) { DiscoveryJob.perform_now(repository) }
  end

  test "retries discovery for the same repository when GitHub rate limits the scan" do
    repository = repositories(:one)
    repository.stub(:scan_lockfiles, -> { raise Octokit::TooManyRequests }) do
      assert_enqueued_with(job: DiscoveryJob, args: [ repository ]) { DiscoveryJob.perform_now(repository) }
    end
  end
end
