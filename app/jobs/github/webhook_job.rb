module GitHub
  class WebhookJob < ApplicationJob
    retry_on Octokit::TooManyRequests, Octokit::ServerError, wait: :polynomially_longer
    HANDLERS = {
      "installation" => Webhooks::InstallationHandler,
      "installation_repositories" => Webhooks::InstallationRepositoriesHandler,
      "repository" => Webhooks::RepositoryHandler,
      "organization" => Webhooks::OrganizationHandler,
      "installation_target" => Webhooks::InstallationTargetHandler,
      "github_app_authorization" => Webhooks::GitHubAppAuthorizationHandler
    }.freeze

    def perform(event:, payload:, delivery_id:)
      return unless WebhookDelivery.events.key?(event)
      delivery = WebhookDelivery.find_or_create_by!(delivery_id: delivery_id) { |d| d.assign_attributes(event: event, payload: {}) }
      delivery.with_lock do
        return if delivery.processed?
        if (handler = HANDLERS[event])
          handler.handle(payload)
        elsif (repo = GitHubInstallation.active.find_by(github_id: payload.dig(:installation, :id))&.repositories&.active&.find_by(github_id: payload.dig(:repository, :id)))
          case event
          when "pull_request"
            repo.libraries.each { |lib| PullRequestCheckJob.perform_later(lib, payload.fetch(:number)) }
          when "push"
            if payload[:ref] == "refs/heads/#{repo.default_branch}"
              DiscoveryJob.perform_later(repo)
              repo.refresh_open_checks
            end
          when "workflow_run"
            if payload[:action] == "completed"
              execution = Execution.joins(:consumer).where(consumers: { repository_id: repo.id }).find_by(workflow_run_id: payload.dig(:workflow_run, :id))
              execution&.finish!("incomplete", "workflow_ended") if execution&.status == "pending"
            end
          end
        end
        delivery.mark_processed!
      end
    end
  end
end
