module ApplicationHelper
  def nav_link_classes(active:, mobile: false)
    class_names("nav-link", "nav-link--mobile": mobile, "nav-link--active": active)
  end
end
