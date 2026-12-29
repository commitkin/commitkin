require "stringio"

class MCPRequestLimit
  MAX_BYTES = 64.kilobytes
  WEBHOOK_MAX_BYTES = 5.megabytes

  def initialize(app)
    @app = app
  end

  def call(env)
    limit = limit_for(env["PATH_INFO"])
    return @app.call(env) unless limit

    return too_large if env["CONTENT_LENGTH"].to_i > limit

    # Rails parses parameters before the MCP transport runs. Rack input may be non-rewindable.
    if (input = env["rack.input"])
      body = input.read(limit + 1).to_s
      return too_large if body.bytesize > limit

      env["rack.input"] = StringIO.new(body)
    end
    @app.call(env)
  end

  private

  def limit_for(path)
    if path.match?(%r{\A/+(?:mcp(?:/+public)?|oauth/+register)(?:\.[^/]+)?/*\z})
      MAX_BYTES
    elsif path.match?(%r{\A/+webhooks/+github(?:\.[^/]+)?/*\z})
      WEBHOOK_MAX_BYTES
    end
  end

  def too_large
    [ 413, { "cache-control" => "no-store" }, [] ]
  end
end
