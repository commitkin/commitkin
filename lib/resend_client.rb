class ResendClient
  def initialize(api_key:)
    @connection = Faraday.new(url: "https://api.resend.com", request: { timeout: 5, open_timeout: 2 }) do |f|
      f.headers["Authorization"] = "Bearer #{api_key}"
      f.request :json
      f.response :raise_error, include_request: false
    end
  end

  def send_email(from:, to:, subject:, text:, idempotency_key:)
    @connection.post("/emails", { from:, to: [ to ], subject:, text: }, "Idempotency-Key" => idempotency_key)
  end
end
