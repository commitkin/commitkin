class ValidateRemoteIp
  def initialize(app)
    @app = app
  end

  def call(env)
    # Rails resolves the IP lazily, and the request logger reads it before ShowExceptions.
    begin
      ActionDispatch::Request.new(env).remote_ip
    rescue ActionDispatch::RemoteIp::IpSpoofAttackError
      return [ 400, {}, [] ]
    end

    @app.call(env)
  end
end
