module CoverageAccess
  extend ActiveSupport::Concern

  private

  def visible_repositories
    @visible_repositories ||= Current.user.accessible_repositories.active
  end

  def administer!(repo)
    install = repo.github_installation
    raise ActiveRecord::RecordNotFound if install.personal? || install.suspended?
    member = Current.user.github_client.organization_membership(install.account.login, user: Current.user.github_user.login)
    raise ActiveRecord::RecordNotFound unless member.state == "active" && member.role == "admin"
  rescue Octokit::NotFound, Octokit::Forbidden
    raise ActiveRecord::RecordNotFound
  end
end
