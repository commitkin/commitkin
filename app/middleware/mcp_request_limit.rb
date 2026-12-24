require "stringio"

class MCPRequestLimit
  MAX_BYTES = 64.kilobytes

  def initialize(app)
    @app = app
  end

  def call(env)
    return @app.call(env) unless env["PATH_INFO"].match?(%r{\A/+(?:mcp(?:/+public)?|oauth/+register)(?:\.[^/]+)?/*\z})

    return too_large if env["CONTENT_LENGTH"].to_i > MAX_BYTES

    # Rails parses parameters before the MCP transport runs. Rack input may be non-rewindable.
    if (input = env["rack.input"])
      body = input.read(MAX_BYTES + 1).to_s
      return too_large if body.bytesize > MAX_BYTES

      env["rack.input"] = StringIO.new(body)
    end
    @app.call(env)
  end

  private

  def too_large
    [ 413, { "cache-control" => "no-store" }, [] ]
  end
end
