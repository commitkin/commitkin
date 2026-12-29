class MCPRegistrationsController < ActionController::API
  wrap_parameters false
  before_action :no_store
  rate_limit to: 10, within: 1.minute, name: "minute"
  rate_limit to: 20, within: 1.hour, name: "hour"

  def create
    return head :unsupported_media_type unless request.media_type == "application/json"

    # Registration metadata comes only from JSON. Filtering malformed fields would apply defaults.
    result = MCPClient::Registration.new(request.request_parameters).register
    render json: result, status: result.key?(:error) ? :bad_request : :created
  end
end
