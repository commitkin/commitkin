class ExpireExecutionsJob < ApplicationJob
  def perform
    Execution.expire_overdue
  end
end
