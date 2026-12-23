class CLIDevicesController < ActionController::API
  before_action :no_store
  rate_limit to: 10, within: 10.minutes, only: :create, name: "start"
  rate_limit to: 120, within: 1.minute, only: :token, name: "poll"

  def create
    device_name = params.expect(:device_name)
    return head :bad_request unless device_name.is_a?(String)

    codes = CLIDeviceAuthorization.start!(device_name:)
    render json: codes.merge(verification_uri: cli_login_url)
  rescue ActiveRecord::RecordInvalid
    head :bad_request
  end

  def token
    device_code = params.expect(:device_code)
    return head :bad_request unless device_code.is_a?(String) && /\A[0-9a-f]{64}\z/.match?(device_code)

    result = CLIDeviceAuthorization.redeem(device_code)
    render json: result, status: result.key?(:error) ? :bad_request : :ok
  end
end
