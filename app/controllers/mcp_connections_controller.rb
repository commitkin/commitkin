class MCPConnectionsController < ApplicationController
  def update
    id, input = params.expect(:id, mcp_connection: [ :name ])
    return head :bad_request unless input[:name].is_a?(String)

    connection = Current.user.rename_mcp_connection(id, input[:name])
    if connection.errors.empty?
      redirect_to account_path(anchor: "mcp-connections"), notice: t(".saved"), status: :see_other
    else
      redirect_to account_path(anchor: "mcp-connections"), alert: connection.errors.full_messages.to_sentence, status: :see_other
    end
  end

  def destroy
    Current.user.revoke_mcp_connection!(params.expect(:id))
    redirect_to account_path(anchor: "mcp-connections"), notice: t(".revoked"), status: :see_other
  end
end
