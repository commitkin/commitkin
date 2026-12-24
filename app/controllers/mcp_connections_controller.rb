class MCPConnectionsController < ApplicationController
  def destroy
    Current.user.revoke_mcp_connection!(params.expect(:id))
    redirect_to account_path(anchor: "mcp-connections"), notice: t(".revoked"), status: :see_other
  end
end
