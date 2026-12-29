class MCPGuideController < ApplicationController
  allow_unauthenticated_access
  layout "marketing"

  def show
    expires_in 10.minutes, public: true unless authenticated?
    @origin = Rails.configuration.x.compatibility_origin
    @connected = Rails.configuration.x.mcp_connected
  end
end
