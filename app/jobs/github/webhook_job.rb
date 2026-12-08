module GitHub
  class WebhookJob < ApplicationJob
    retry_on Erasure::Pending, wait: :polynomially_longer
    retry_on Octokit::TooManyRequests, Octokit::ServerError, wait: :polynomially_longer

    HANDLERS = {
      "installation" => Webhooks::InstallationHandler,
      "installation_repositories" => Webhooks::InstallationRepositoriesHandler,
      "installation_target" => Webhooks::InstallationTargetHandler,
      "repository" => Webhooks::RepositoryHandler,
      "push" => Webhooks::PushHandler,
      "pull_request" => Webhooks::PullRequestHandler,
      "workflow_run" => Webhooks::WorkflowRunHandler,
      "github_app_authorization" => Webhooks::GitHubAppAuthorizationHandler
    }.freeze

    def perform(delivery)
      delivery.with_lock do
        return if delivery.processed?

        HANDLERS.fetch(delivery.event).handle(delivery.payload.deep_symbolize_keys)
        delivery.mark_processed!
      end
    end
  end
end
