class UserInstallationsSyncJob < ApplicationJob
  retry_on Octokit::ServerError, wait: :polynomially_longer, attempts: 5

  def perform(user)
    user.sync_installations
  end
end
