require "test_helper"

class ErasureJobTest < ActiveJob::TestCase
  setup { @erasure = create(:erasure) }

  test "finishes the erasure" do
    assert_called(@erasure, :finish!) { ErasureJob.perform_now(@erasure) }
  end

  test "retries the same erasure while remote removal is pending" do
    @erasure.stub(:finish!, -> { raise Erasure::RemotePending }) do
      assert_enqueued_with(job: ErasureJob, args: [ @erasure ]) { ErasureJob.perform_now(@erasure) }
    end
  end
end
