require "uri"

class DiscordWebhookClient
  ALLOWED_HOSTS = %w[discord.com discordapp.com ptb.discord.com canary.discord.com].freeze

  class InvalidWebhookURL < StandardError; end

  def self.valid_url?(raw)
    uri = URI.parse(raw.to_s.strip)
    uri.is_a?(URI::HTTPS) &&
      ALLOWED_HOSTS.include?(uri.host.to_s.downcase) &&
      uri.path.to_s.start_with?("/api/webhooks/")
  rescue URI::InvalidURIError
    false
  end

  def initialize(webhook_url:)
    raise InvalidWebhookURL, "Discord webhook URL must be an https://discord.com/api/webhooks/... endpoint" unless self.class.valid_url?(webhook_url)

    @uri = URI.parse(webhook_url.strip)
    @connection = Faraday.new(url: "#{@uri.scheme}://#{@uri.host}", request: { timeout: 5, open_timeout: 2 }) do |f|
      f.request :json
      f.response :raise_error, include_request: false
    end
  end

  def send_embed(username:, title:, description:, color:, avatar_url: nil)
    payload = {
      username: username.to_s.first(80),
      embeds: [ { title: title.to_s.first(256), description: description.to_s.first(4096), color: color.to_i } ]
    }
    payload[:avatar_url] = avatar_url if avatar_url.present?
    @connection.post(@uri.request_uri, payload)
  end
end
