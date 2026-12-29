class HomeController < ApplicationController
  allow_unauthenticated_access
  prepend_after_action :exclude_uptime_probe, only: :show
  layout "marketing"

  def show
    measure_page "homepage"
    @mcp_connected = Rails.configuration.x.mcp_connected
    return if request.host.downcase == PublicHosts::MARKETING

    if authenticated?
      redirect_to libraries_path
    elsif request.host.downcase == PublicHosts::APP
      redirect_to new_session_path
    end
  end

  private

  def exclude_uptime_probe
    return unless request.host.downcase == PublicHosts::MARKETING && request.get? && request.fullpath == "/"
    return unless response.successful? && request.user_agent == "AppSignalBot/1.0 (+https://appsignal.com)"

    AppsignalFilter.ignore_success("Uptime#homepage", original: "HomeController#show")
  end
end
