require "test_helper"

class DiscoveryJobTest < ActiveJob::TestCase
  test "scans the repository's lockfiles" do
    repository = repositories(:one)

    assert_called(repository, :scan_lockfiles) { DiscoveryJob.perform_now(repository) }
  end

  test "retries discovery for the same repository when GitHub rate limits the scan" do
    repository = repositories(:one)
    [ Octokit::TooManyRequests, Octokit::AbuseDetected ].each do |error|
      repository.stub(:scan_lockfiles, -> { raise error }) do
        assert_enqueued_with(job: DiscoveryJob, args: [ repository ]) { DiscoveryJob.perform_now(repository) }
      end
    end
  end

  test "discards discovery when the repository is no longer found" do
    repository = repositories(:one)
    repository.stub(:scan_lockfiles, -> { raise Octokit::NotFound }) do
      assert_no_enqueued_jobs(only: DiscoveryJob) { DiscoveryJob.perform_now(repository) }
    end
  end
end
