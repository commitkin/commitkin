module ApplicationHelper
  def app_link(path)
    request.host == PublicHosts::MARKETING ? "https://#{PublicHosts::APP}#{path}" : path
  end

  def marketing_link(path)
    request.host == PublicHosts::APP ? "https://#{PublicHosts::MARKETING}#{path}" : path
  end

  def page_title
    [ content_for(:title), t("layouts.app_name") ].compact_blank.join(" · ")
  end

  def menu_actions
    "keydown.esc@window->menu#escape click@window->menu#dismiss focusin@window->menu#dismiss " \
      "turbo:before-cache@document->menu#close resize@window->menu#checkVisibility"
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

  def agent_skill_link
    link_to t("shared.install_agent_skill"), app_link(cli_path(anchor: "install-skills")), class: "text-link"
  end

  def github_app_install_url
    "https://github.com/apps/#{Rails.configuration.x.github_app.slug}/installations/new"
  end
end
