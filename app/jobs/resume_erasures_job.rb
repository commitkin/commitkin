class ResumeErasuresJob < ActiveJob::Base
  queue_as :solid_queue_recurring
  after_perform { AppsignalFilter.ignore_maintenance(self) }

  def perform
    Erasure.unfinished.find_each { |erasure| ErasureJob.perform_later(erasure) }
  end
end
