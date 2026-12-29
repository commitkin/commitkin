class RobotsController < ApplicationController
  allow_unauthenticated_access

  APP_DISALLOW = %w[/session /auth/ /cli/ /oauth/ /api/ /mcp /erasures /account /packages /runs /enrollments /consumers /runner/ /webhooks/].freeze

  def show
    expires_in 1.hour, public: true
    body = if request.host.downcase == PublicHosts::APP
      [ "User-agent: *", "Allow: /cli", *APP_DISALLOW.map { "Disallow: #{it}" }, "" ].join("\n")
    else
      "User-agent: *\nAllow: /\n\nSitemap: https://#{PublicHosts::MARKETING}/sitemap.xml\n"
    end
    render plain: body
  end
end
