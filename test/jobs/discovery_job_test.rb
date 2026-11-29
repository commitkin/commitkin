require "test_helper"

class DiscoveryJobTest < ActiveJob::TestCase
  test "scans the repository's lockfiles" do
    repository = repositories(:one)

    assert_called(repository, :scan_lockfiles) { DiscoveryJob.perform_now(repository) }
  end
end
