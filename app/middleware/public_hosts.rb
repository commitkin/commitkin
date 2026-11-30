class PublicHosts
  MARKETING = "www.commitkin.com"
  APP = "app.commitkin.com"
  MARKETING_FILES = %w[/favicon.ico /icon.png /icon.svg /robots.txt]

  def initialize(app)
    @app = app
  end

  def call(env)
    request = ActionDispatch::Request.new(env)
    case request.host
    when "commitkin.com"
      return [ 301, { "location" => "https://#{MARKETING}#{request.fullpath}" }, [] ]
    when MARKETING
      public_page = request.path == "/" || request.path.start_with?("/assets/") || MARKETING_FILES.include?(request.path)
      return [ 404, {}, [] ] unless (request.get? || request.head?) && public_page
    end

    @app.call(env)
  end
end
