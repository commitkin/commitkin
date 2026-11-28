class RecordExecutionMeasurements < ActiveRecord::Migration[8.1]
  def change
    add_column :executions, :locked_version, :string
    add_column :executions, :runner_seconds, :integer
    add_column :executions, :finished_at, :datetime
  end
end
