class UserInstallationsSynchronizer
  def initialize(user)
    @user = user
  end

  def sync
    return unless @user.github_token_usable?

    api_installations = @user.github_client.list_user_installations.installations
    commitkin_app_id = Rails.application.config.x.github_app.id

    commitkin_installations = api_installations.select do |installation_payload|
      installation_payload.app_id == commitkin_app_id
    end

    synced_installation_ids = commitkin_installations.map do |installation_payload|
      GitHub::InstallationLookup.new(installation_payload.id).upsert(installation_payload)
      github_installation = GitHubInstallation.find_by!(github_id: installation_payload.id)

      RepositorySyncJob.perform_later(github_installation)

      role = determine_user_role(github_installation, installation_payload)

      existing = UserGitHubInstallation.exists?(
        user_id: @user.id,
        github_installation_id: github_installation.id
      )

      UserGitHubInstallation.upsert(
        {
          user_id: @user.id,
          github_installation_id: github_installation.id,
          role: role,
          synced_at: Time.current
        },
        unique_by: [ :user_id, :github_installation_id ]
      )

      unless existing
        Rails.event.notify(
          "user_installation.created",
          distinct_id: @user.id,
          user_id: @user.id,
          github_installation_id: github_installation.id,
          role: role
        )
      end

      github_installation.id
    end

    @user.user_github_installations.where.not(
      github_installation_id: synced_installation_ids
    ).destroy_all

    @user.mark_installations_synced!
  end

  private

  def determine_user_role(github_installation, installation_payload)
    account_login = installation_payload.account.login

    case installation_payload.account.type
    when "User"
      "admin" if github_installation.account_id == @user.github_user_id
    when "Organization"
      membership = @user.github_client.organization_membership(account_login, user: @user.github_user.login)
      membership.state == "active" ? membership.role : nil
    else
      nil
    end
  rescue Octokit::NotFound, Octokit::Forbidden => e
    Rails.logger.warn("[UserInstallationsSynchronizer] Could not determine role for #{account_login}: #{e.class}: #{e.message}")
    nil
  end
end
