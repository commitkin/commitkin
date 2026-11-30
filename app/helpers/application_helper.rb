module ApplicationHelper
  def app_link(path)
    request.host == PublicHosts::MARKETING ? "https://#{PublicHosts::APP}#{path}" : path
  end

  def marketing_home_link
    request.host == PublicHosts::APP ? root_url(host: PublicHosts::MARKETING, protocol: "https") : root_path
  end

  def page_title
    [ content_for(:title), t("layouts.app_name") ].compact_blank.join(" · ")
  end

  def nav_link_to(label, path, sections:)
    current = sections.include?(controller_path)
    link_to label, path, class: "nav-link", "aria-current": ("page" if current)
  end

  def time_ago(time)
    t("time_ago", time: time_ago_in_words(time))
  end

  def docs_url(anchor = nil)
    [ Rails.configuration.x.docs_url, anchor ].compact.join("#")
  end

  def github_app_install_url
    "https://github.com/apps/#{Rails.configuration.x.github_app.slug}/installations/new"
  end
end
