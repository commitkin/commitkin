class ClearFinishedJobsJob < ActiveJob::Base
  queue_as :solid_queue_recurring
  after_perform { AppsignalFilter.ignore_maintenance(self) }

  def perform
    SolidQueue::Job.clear_finished_in_batches(sleep_between_batches: 0.3)
  end
end
