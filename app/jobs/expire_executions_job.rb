class ExpireExecutionsJob < ApplicationJob
  after_perform { AppsignalFilter.ignore_maintenance(self) }

  def perform
    Execution.expire_overdue
  end
end
