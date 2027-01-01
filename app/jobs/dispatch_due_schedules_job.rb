class DispatchDueSchedulesJob < ApplicationJob
  limits_concurrency key: -> { "ecosystem-schedules" }

  def perform
    EcosystemSchedule.dispatch_due!
  end
end
