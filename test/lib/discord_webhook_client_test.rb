require "test_helper"

class DiscordWebhookClientTest < ActiveSupport::TestCase
  test "validates allowed Discord HTTPS webhook URLs and rejects SSRF targets" do
    assert DiscordWebhookClient.valid_url?("https://discord.com/api/webhooks/12345/secret-token")
    assert DiscordWebhookClient.valid_url?("https://discordapp.com/api/webhooks/12345/secret-token")

    refute DiscordWebhookClient.valid_url?("http://discord.com/api/webhooks/12345/secret")
    refute DiscordWebhookClient.valid_url?("https://169.254.169.254/api/webhooks/12345/secret")
    refute DiscordWebhookClient.valid_url?("https://discord.com/channels/12345")

    assert_raises(DiscordWebhookClient::InvalidWebhookURL) do
      DiscordWebhookClient.new(webhook_url: "https://example.com/api/webhooks/1/2")
    end
  end

  test "posts structured embed payload to Discord webhook" do
    stub = stub_request(:post, "https://discord.com/api/webhooks/123/abc")
      .with(body: hash_including("username" => "Commitkin"))
      .to_return(status: 204, body: "")

    DiscordWebhookClient.new(webhook_url: "https://discord.com/api/webhooks/123/abc").send_embed(
      username: "Commitkin",
      title: "Passed",
      description: "All suites green",
      color: 0x57ab5a
    )

    assert_requested stub
  end
end
