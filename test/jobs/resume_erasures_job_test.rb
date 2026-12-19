require "test_helper"

class ResumeErasuresJobTest < ActiveJob::TestCase
  test "resumes only unfinished erasures" do
    unfinished = create(:erasure)
    create(:erasure, completed_at: Time.current)

    assert_enqueued_jobs 1, only: ErasureJob do
      ResumeErasuresJob.perform_now
    end
    assert_enqueued_with(job: ErasureJob, args: [ unfinished ])
  end
end
