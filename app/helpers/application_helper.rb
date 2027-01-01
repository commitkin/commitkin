module ApplicationHelper
  def web_analytics_tag
    config = Rails.configuration.x
    return unless config.posthog_project_token.present? && config.posthog_ingestion_host.present?
    return unless %w[home findings why mcp_guide cli].include?(controller_path) && content_for?(:canonical)
    return if authenticated? || cookies[analytics_pause_cookie_name] || !count_analytics?

    Rails.error.handle do
      source = params[:ref] == "github-outreach" ? "github-outreach" : AnalyticsCounter.referral_domain(request.referer)
      tag.meta(name: "posthog", content: config.posthog_project_token, data: {
        host: config.posthog_ingestion_host, opt_out: analytics_opt_out_cookie_name, pause: analytics_pause_cookie_name, source:
      })
    end
  end

  def acquisition_attributes
    return unless @referrer_category

    tag.attributes(data: { controller: "acquisition", acquisition_url_value: analytics_events_path,
      acquisition_view_value: ("#{@acquisition_page}_viewed" if @acquisition_page),
      acquisition_referrer_value: @referrer_category })
  end

  def acquisition_click(event)
    { action: "click->acquisition#capture", acquisition_event: event } if @acquisition_page
  end

  def github_app_link(label, style: "primary", class_name: nil)
    if count_analytics?
      event = label == :install ? "install_clicked" : "manage_access_clicked"
      data = { controller: "acquisition", acquisition_url_value: analytics_events_path,
        action: "click->acquisition#capture", acquisition_event: event }
    end
    link_to t("github.#{label}"), github_app_install_url, class: class_name || "btn btn--#{style}", data:
  end

  def app_link(path)
    request.host.downcase == PublicHosts::MARKETING ? "https://#{PublicHosts::APP}#{path}" : path
  end

  def marketing_link(path)
    request.host.downcase == PublicHosts::APP ? "https://#{PublicHosts::MARKETING}#{path}" : path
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

  def mcp_connection_label(client, name: nil)
    label = t("mcp.connection_label", name: client.name, id: client.uid.last(8))
    name ? t("mcp.named_connection", name:, client: label) : label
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
