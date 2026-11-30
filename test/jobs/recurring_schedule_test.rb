require "test_helper"
require "fugit"

class RecurringScheduleTest < ActiveSupport::TestCase
  test "each production task has a schedule Solid Queue can run" do
    Rails.application.config_for(:recurring, env: "production").each do |name, task|
      assert_instance_of Fugit::Cron, Fugit.parse(task.fetch(:schedule), multi: :fail), name.to_s
    end
  end
end
