class PublicHosts
  MARKETING = "www.commitkin.com"
  APP = "app.commitkin.com"
  LEGACY_BLOG_PATHS = %w[/blog /blog/how-can-we-stop-breaking-each-others-software]
  APEX_APP_PATHS = %w[/cli /install.sh /session/new]
  MARKETING_PATHS = %w[/ /findings /mcp-server /why /privacy /terms /sitemap.xml /robots.txt /.well-known/security.txt /favicon.ico /icon.png /icon.svg /og-card.png] + LEGACY_BLOG_PATHS
  MARKETING_POST_PATHS = %w[/analytics_preference /analytics_events]

  def initialize(app)
    @app = app
  end

  def call(env)
    request = ActionDispatch::Request.new(env)
    case request.host.downcase
    when "commitkin.com"
      target = APEX_APP_PATHS.include?(request.path) ? APP : MARKETING
      return [ 301, { "location" => "https://#{target}#{request.fullpath}" }, [] ]
    when MARKETING
      public_page = MARKETING_PATHS.include?(request.path) || request.path.start_with?("/assets/") ||
        request.path.match?(%r{\A/findings/[a-z0-9-]+(?:\.patch)?\z})
      return @app.call(env) if request.post? && MARKETING_POST_PATHS.include?(request.path)
      return not_found(env, request) unless (request.get? || request.head?) && public_page
    end

    @app.call(env)
  end

  private

  def not_found(env, request)
    return [ 404, {}, [] ] unless request.get? || request.head?

    Rails.application.config.exceptions_app.call(
      env.merge("PATH_INFO" => "/404", "action_dispatch.original_request_method" => request.request_method)
    )
  end
end
