require "test_helper"

class GitHub::WebhookJobTest < ActiveJob::TestCase
  setup do
    @installation = github_installations(:one)
    @repository = repositories(:one)
  end

  test "routes the delivery to its handler and marks it processed" do
    delivery = deliver("installation", action: "created", installation: { id: 123, account: { id: 200_000_123, login: "test-org", type: "Organization" } })

    assert_enqueued_with(job: RepositorySyncJob) { GitHub::WebhookJob.perform_now(delivery) }

    assert delivery.reload.processed?
    assert GitHubInstallation.exists?(github_id: 123)
  end

  test "a processed delivery is not handled again" do
    delivery = deliver("installation", action: "deleted", installation: { id: @installation.github_id })
    delivery.mark_processed!

    assert_no_difference "GitHubInstallation.count" do
      GitHub::WebhookJob.perform_now(delivery)
    end
  end

  test "a pull request schedules a check for the repository's library" do
    library = create(:library, repository: @repository)
    delivery = deliver("pull_request", action: "opened", number: 31, installation: { id: @installation.github_id }, repository: { id: @repository.github_id })

    assert_enqueued_with(job: PullRequestCheckJob, args: [ library, 31 ]) { GitHub::WebhookJob.perform_now(delivery) }
  end

  test "a pull request for an unknown or archived repository is ignored" do
    create(:library, repository: @repository)
    @repository.update!(archived: true)
    delivery = deliver("pull_request", action: "opened", number: 31, installation: { id: @installation.github_id }, repository: { id: @repository.github_id })

    assert_no_enqueued_jobs(only: PullRequestCheckJob) { GitHub::WebhookJob.perform_now(delivery) }
  end

  test "a push to the default branch rescans lockfiles and refreshes open checks" do
    delivery = deliver("push", ref: "refs/heads/main", installation: { id: @installation.github_id }, repository: { id: @repository.github_id })

    assert_called_on_instance_of(Repository, :refresh_open_checks) do
      assert_enqueued_with(job: DiscoveryJob, args: [ @repository ]) { GitHub::WebhookJob.perform_now(delivery) }
    end
  end

  test "a push to another branch is ignored" do
    delivery = deliver("push", ref: "refs/heads/feature", installation: { id: @installation.github_id }, repository: { id: @repository.github_id })

    assert_no_enqueued_jobs(only: DiscoveryJob) { GitHub::WebhookJob.perform_now(delivery) }
  end

  test "a completed workflow run that never reported settles its execution as incomplete" do
    execution = create(:execution, consumer: create(:consumer, :enabled, repository: @repository, library: create(:library, repository: create(:repository, github_installation: @installation))), workflow_run_id: 77)
    delivery = deliver("workflow_run", action: "completed", workflow_run: { id: 77 }, installation: { id: @installation.github_id }, repository: { id: @repository.github_id })

    GitHub::WebhookJob.perform_now(delivery)

    assert_equal [ "incomplete", "workflow_ended" ], [ execution.reload.status, execution.reason ]
  end

  test "a requested workflow run leaves its execution pending" do
    execution = create(:execution, consumer: create(:consumer, :enabled, repository: @repository, library: create(:library, repository: create(:repository, github_installation: @installation))), workflow_run_id: 78)
    delivery = deliver("workflow_run", action: "requested", workflow_run: { id: 78 }, installation: { id: @installation.github_id }, repository: { id: @repository.github_id })

    GitHub::WebhookJob.perform_now(delivery)

    assert_equal "pending", execution.reload.status
  end

  private

  def deliver(event, **payload)
    WebhookDelivery.create!(delivery_id: SecureRandom.uuid, event:, action: payload[:action], payload:)
  end
end
