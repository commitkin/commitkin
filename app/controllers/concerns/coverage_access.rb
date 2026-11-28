module CoverageAccess
  extend ActiveSupport::Concern

  private

  def visible_repositories
    @visible_repositories ||= Current.user.accessible_repositories.active
  end

  def administer!(repo)
    raise ActiveRecord::RecordNotFound unless administrator?(repo)
  end

  def administrator?(repo)
    install = repo.github_installation
    return false if install.suspended?
    return Current.user.github_user_id == install.account_id if install.personal?
    member = Current.user.github_client.organization_membership(install.account.login, user: Current.user.github_user.login)
    member.state == "active" && member.role == "admin"
  rescue Octokit::TooManyRequests
    raise
  rescue Octokit::NotFound, Octokit::Forbidden
    false
  end
end
