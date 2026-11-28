class PosthogEventSubscriber
  def initialize
    @client = PostHog::Client.new(
      api_key: Rails.application.credentials.posthog.api_key!,
      host: "https://us.i.posthog.com",
      on_error: Proc.new { |status, msg| Rails.logger.error("[PostHog] #{status}: #{msg}") },
      test_mode: Rails.env.test?
    )
  end

  def emit(event)
    payload = event[:payload]

    @client.capture(
      distinct_id: payload[:distinct_id].to_s,
      event: event[:name].to_s.tr(".", "_"),
      properties: event_properties(payload, event)
    )
  end

  private

  def event_properties(payload, event)
    properties = payload.except(:distinct_id)
    properties[:tags] = event[:tags] if event[:tags]
    properties[:context] = event[:context] if event[:context]
    properties
  end
end
