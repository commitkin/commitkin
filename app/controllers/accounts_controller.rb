class AccountsController < ApplicationController
  def show
    no_store
    @connections = Current.user.active_mcp_connections
    @personal = GitHubAccount.find_by(github_id: Current.user.github_id)&.installation
    @organizations = access.installations.includes(:account, :repositories).select { it.account.organization? && access.organization_owner?(it) }
    @repository_names = [ @personal, *@organizations ].compact.to_h do |installation|
      [ installation.id, installation.repositories.map(&:full_name).sort ]
    end
    @verified = Current.session.verified_for_erasure?
  end
end
