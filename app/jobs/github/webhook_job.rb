module GitHub
  class WebhookJob < ApplicationJob
    limits_concurrency key: ->(delivery) { delivery.id }
    retry_on Erasure::Pending, wait: :polynomially_longer
    retry_on(*Octokit::RATE_LIMITED_ERRORS, Octokit::ServerError, Faraday::ConnectionFailed, Faraday::TimeoutError, wait: :polynomially_longer)

    HANDLERS = {
      "installation" => Webhooks::InstallationHandler,
      "installation_repositories" => Webhooks::InstallationRepositoriesHandler,
      "installation_target" => Webhooks::InstallationTargetHandler,
      "repository" => Webhooks::RepositoryHandler,
      "push" => Webhooks::PushHandler,
      "pull_request" => Webhooks::PullRequestHandler,
      "issue_comment" => Webhooks::IssueCommentHandler,
      "workflow_run" => Webhooks::WorkflowRunHandler,
      "github_app_authorization" => Webhooks::GitHubAppAuthorizationHandler
    }.freeze

    def perform(delivery)
      delivery.process! { |payload| HANDLERS.fetch(delivery.event).handle(payload) }
    end
  end
end
