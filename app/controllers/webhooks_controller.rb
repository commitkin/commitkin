class WebhooksController < ActionController::API
  rate_limit to: 300, within: 1.minute, only: :github

  def github
    return head :unauthorized unless valid_signature?

    event = request.headers["X-GitHub-Event"]
    delivery_id = request.headers["X-GitHub-Delivery"]
    return head :bad_request if event.blank? || delivery_id.blank?
    return head :no_content unless WebhookDelivery.events.key?(event)

    payload = JSON.parse(raw_payload)
    WebhookDelivery.receive!(delivery_id:, event:, action: payload["action"], payload:)
    head :ok
  rescue JSON::ParserError
    head :bad_request
  end

  private

  def raw_payload
    @raw_payload ||= request.raw_post.force_encoding("UTF-8")
  end

  def valid_signature?
    provided = request.headers["X-Hub-Signature-256"].to_s
    expected = "sha256=" + OpenSSL::HMAC.hexdigest("SHA256", Rails.configuration.x.github_app.webhook_secret!, raw_payload)
    provided.present? && ActiveSupport::SecurityUtils.secure_compare(provided, expected)
  end
end
