class ExpireExecutionsJob < ApplicationJob
  def perform
    Execution.where(status: "pending", created_at: ...1.hour.ago).find_each { |execution| execution.finish!("incomplete", "timed_out") }
  end
end
