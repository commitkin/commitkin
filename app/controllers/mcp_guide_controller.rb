class McpGuideController < ApplicationController
  allow_unauthenticated_access
  layout "marketing"

  def show
    @origin = Rails.configuration.x.compatibility_origin
    @connected = Rails.configuration.x.mcp_connected
  end
end
