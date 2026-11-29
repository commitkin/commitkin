module ApplicationHelper
  def nav_link_classes(active:, mobile: false)
    class_names("nav-link", "nav-link--mobile": mobile, "nav-link--active": active)
  end

  def github_app_install_url
    "https://github.com/apps/#{Rails.configuration.x.github_app.slug}/installations/new"
  end
end
