require "test_helper"

class GitHub::Webhooks::WorkflowRunHandlerTest < ActiveSupport::TestCase
  setup do
    @execution = create(:execution, workflow_run_id: 77)
    @repository = @execution.consumer.repository
  end

  test "a completed run that never reported settles its execution as incomplete" do
    handle("completed")

    assert_equal [ "incomplete", "workflow_ended" ], [ @execution.reload.status, @execution.reason ]
  end

  test "a requested run leaves its execution pending" do
    handle("requested")

    assert_equal "pending", @execution.reload.status
  end

  private

  def handle(action)
    GitHub::Webhooks::WorkflowRunHandler.handle(action:, workflow_run: { id: 77 },
      installation: { id: @repository.github_installation.github_id }, repository: { id: @repository.github_id })
  end
end
