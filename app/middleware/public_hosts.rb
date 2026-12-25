class PublicHosts
  MARKETING = "www.commitkin.com"
  APP = "app.commitkin.com"
  LEGACY_BLOG_PATHS = %w[/blog /blog/how-can-we-stop-breaking-each-others-software]
  MARKETING_PATHS = %w[/ /findings /mcp-server /why /privacy /favicon.ico /icon.png /icon.svg /robots.txt] + LEGACY_BLOG_PATHS
  MARKETING_POST_PATHS = %w[/analytics_preference /analytics_events]

  def initialize(app)
    @app = app
  end

  def call(env)
    request = ActionDispatch::Request.new(env)
    case request.host
    when "commitkin.com"
      return [ 301, { "location" => "https://#{MARKETING}#{request.fullpath}" }, [] ]
    when MARKETING
      public_page = MARKETING_PATHS.include?(request.path) || request.path.start_with?("/assets/") ||
        request.path.match?(%r{\A/findings/[a-z0-9-]+(?:\.patch)?\z})
      return @app.call(env) if request.post? && MARKETING_POST_PATHS.include?(request.path)
      return [ 404, {}, [] ] unless (request.get? || request.head?) && public_page
    end

    @app.call(env)
  end
end
