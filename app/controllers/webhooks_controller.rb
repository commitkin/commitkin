class WebhooksController < ApplicationController
  skip_before_action :verify_authenticity_token
  skip_before_action :require_authentication

  def github
    unless verify_signature(raw_payload)
      Rails.logger.warn("GitHub webhook signature verification failed")
      head :unauthorized
      return
    end

    event = request.headers["X-GitHub-Event"].downcase
    delivery_id = request.headers["X-GitHub-Delivery"]

    payload = JSON.parse(raw_payload).deep_symbolize_keys
    action = payload[:action]

    Rails.logger.info do
      [
        Rainbow("Received GitHub webhook").bright.green,
        "event=#{Rainbow(event.inspect).cyan}",
        "action=#{Rainbow(action.inspect).magenta}",
        "delivery_id=#{Rainbow(delivery_id.inspect).yellow}"
      ].join(" ")
    end

    GitHub::WebhookJob.perform_later(event:, payload:, delivery_id:) if WebhookDelivery.events.key?(event)

    head :ok
  rescue JSON::ParserError => error
    Rails.logger.warn("GitHub webhook payload could not be parsed as JSON: #{error.message}")
    head :bad_request
  end

  private

  def raw_payload
    @raw_payload ||= request.raw_post.force_encoding("UTF-8")
  end

  def verify_signature(raw_payload)
    secret = ENV.fetch("GITHUB_APP_WEBHOOK_SECRET") { Rails.application.credentials.github_app.webhook_secret! }

    provided_signature = request.headers["X-Hub-Signature-256"]
    expected_signature = "sha256=" + OpenSSL::HMAC.hexdigest(OpenSSL::Digest.new("sha256"), secret, raw_payload)

    secure_compare_signatures?(provided_signature, expected_signature)
  end

  def secure_compare_signatures?(provided_signature, expected_signature)
    return false if provided_signature.blank?

    ActiveSupport::SecurityUtils.secure_compare(provided_signature, expected_signature)
  rescue ArgumentError
    false
  end
end
