require "test_helper"

class GitHub::Webhooks::PullRequestHandlerTest < ActiveJob::TestCase
  setup { @repository = repositories(:one) }

  test "schedules a check for the repository's package" do
    library = create(:library, repository: @repository)

    assert_enqueued_with(job: PullRequestCheckJob, args: [ library, 31 ]) { handle }
  end

  test "ignores an archived repository" do
    create(:library, repository: @repository)
    @repository.update!(archived: true)

    assert_no_enqueued_jobs(only: PullRequestCheckJob) { handle }
  end

  private

  def handle
    GitHub::Webhooks::PullRequestHandler.handle(action: "opened", number: 31,
      installation: { id: @repository.github_installation.github_id }, repository: { id: @repository.github_id })
  end
end
