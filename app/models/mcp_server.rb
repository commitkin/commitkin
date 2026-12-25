class MCPServer
  TEXT = { type: "string", minLength: 1, maxLength: 200 }
  PAGE = { type: "integer", minimum: 1, maximum: 100_000 }
  REPOSITORY = { **TEXT, pattern: "^[A-Za-z0-9-]+/[A-Za-z0-9_.-]+$" }
  UUID = { type: "string", pattern: "^[a-f0-9]{8}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{12}$" }

  def initialize(user: nil, diagnostics: false)
    @server = MCP::Server.new(name: "commitkin", version: "1.0.0",
      instructions: I18n.t!("mcp.instructions"))
    tool("search_findings",
      query: TEXT, package: TEXT, downstream: TEXT, language: TEXT, page: PAGE,
      outcome: { type: "string", enum: %w[verified_local review_required provenance_changed comparison_only] }) do |**args|
      FindingCatalog.new.search(**args)
    end
    tool("get_finding", required: %w[id], id: TEXT) { |id:| FindingCatalog.new.details(id:) }
    repository_tools(user, diagnostics) if user
  end

  def call(env, &on_success)
    origin = Rails.configuration.x.compatibility_origin
    transport = MCP::Server::Transports::StreamableHTTPTransport.new(@server, stateless: true, enable_json_response: true,
      serve_subscriptions_listen: false,
      allowed_hosts: [ URI(origin).host ], allowed_origins: [ origin ], max_request_bytes: MCPRequestLimit::MAX_BYTES)
    response = transport.call(env)
    on_success.call if on_success && successful_result?(*response)
    response
  end

  private

  def successful_result?(status, headers, body)
    return false unless status == 200 && headers["content-type"] == "application/json"

    # Both JSON-RPC errors and failed tool calls can have an HTTP 200 response.
    result = JSON.parse(body.sole)["result"]
    result.is_a?(Hash) && !result["isError"]
  end

  def repository_tools(user, diagnostics)
    tool("list_consumers",
      required: %w[producer], producer: REPOSITORY, consumer: REPOSITORY, page: PAGE) do |**args|
      MCPEvidence.new(user).consumers(**args)
    end
    tool("investigate_pr",
      url: TEXT, producer: REPOSITORY, number: { type: "integer", minimum: 1, maximum: 2_147_483_647 }, page: PAGE) do |**args|
      MCPEvidence.new(user).pull_request(**args)
    end
    tool("get_run", required: %w[run], run: UUID, page: PAGE) { |**args| MCPEvidence.new(user).run(**args) }
    return unless diagnostics

    tool("get_failure_details",
      required: %w[run execution], run: UUID, execution: UUID) { |**args| MCPEvidence.new(user).failure(**args) }
  end

  def tool(name, required: [], **properties, &operation)
    description = I18n.t!("mcp.tools.#{name}")
    respond = method(:respond)
    @server.define_tool(name:, description:,
      input_schema: { type: "object", properties:, required:, additionalProperties: false },
      annotations: { read_only_hint: true, destructive_hint: false, idempotent_hint: true }) do |server_context:, **args|
      respond.call(name, operation, args)
    end
  end

  def respond(name, operation, args)
    start = Process.clock_gettime(Process::CLOCK_MONOTONIC)
    status = "error"
    data = operation.call(**args)
    status = data[:total] == 0 ? "empty" : "success"
    MCP::Tool::Response.new([ { type: "text", text: summary(name, data) } ], structured_content: data)
  rescue ActiveRecord::RecordNotFound
    error(:unavailable)
  rescue ActiveRecord::SoleRecordExceeded
    error(:ambiguous)
  rescue MCPEvidence::InvalidSelector
    error(:invalid_selector)
  rescue User::Access::Expired
    error(:expired)
  ensure
    Appsignal.increment_counter("mcp.tools", 1, tool: name, status:)
    Appsignal.add_distribution_value("mcp.duration_ms", (Process.clock_gettime(Process::CLOCK_MONOTONIC) - start) * 1000, tool: name)
  end

  def summary(name, data)
    case name
    when "get_finding"
      data.values_at(:headline, :impact, :scope, :qualification, :fix, :url).compact.join("\n")
    when "get_failure_details"
      lines = [ data.fetch(:verdict) ]
      lines << I18n.t!("mcp.summary.truncated") if data[:truncated]
      data.slice(:base, :candidate, :setup).each do |side, text|
        lines << I18n.t!("mcp.summary.#{side}") << text
      end
      lines.join("\n")
    when "search_findings"
      page(data, I18n.t!("mcp.summary.historical")) do |row|
        [ row[:id], row[:headline], row[:qualification] || I18n.t!("mcp.summary.comparison_only"), row[:url] ]
      end
    when "list_consumers"
      page(data, I18n.t!("mcp.summary.discovery")) do |row|
        [ row[:repository], row[:lockfile], row[:reason] || row[:state] ]
      end
    when "investigate_pr", "get_run"
      context = [ I18n.t!("mcp.summary.run", **data.slice(:run, :status, :url)) ]
      data.fetch(:private_counts).each do |status, count|
        context << I18n.t!("checks.private_apps", count:, outcome: I18n.t!("coverage_states.#{status}"))
      end
      page(data, context.join("\n"), heading: :run_page, count: data.fetch(:results).size) do |row|
        [ row[:repository], row[:verdict], (I18n.t!("mcp.summary.advisory") if row[:advisory]), row[:execution] ]
      end
    end
  end

  def page(data, context, heading: :page, count: data.fetch(:total))
    title = I18n.t!("mcp.summary.#{heading}", count:, page: data.fetch(:page), context:)
    rows = data.fetch(:results).map { |row| yield(row).compact.join(" · ") }
    [ title, *rows ].join("\n")
  end

  def error(key)
    MCP::Tool::Response.new([ { type: "text", text: I18n.t!("mcp.errors.#{key}") } ], error: true)
  end
end
