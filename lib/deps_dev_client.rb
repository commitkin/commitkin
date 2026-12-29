require "uri"

class DepsDevClient
  DEFAULT_HOST = "https://api.deps.dev"
  USER_AGENT = "Commitkin"
  EmptyDependents = Data.define(:dependent_count, :direct_dependent_count, :indirect_dependent_count, :sample_dependents)

  def initialize(host: DEFAULT_HOST, connection: nil)
    @connection = connection || Faraday.new(url: host, request: { open_timeout: 3, timeout: 10 }, headers: { "User-Agent" => USER_AGENT }) do |f|
      f.response :json
    end
  end

  def dependents(module_path, version)
    return empty_dependents if module_path.blank? || version.blank?

    encoded_module = URI.encode_www_form_component(module_path)
    encoded_version = URI.encode_www_form_component(version)
    response = @connection.get("/v3/systems/go/packages/#{encoded_module}/versions/#{encoded_version}:dependents")
    return empty_dependents unless response.success? && response.body.is_a?(Hash)

    body = response.body
    samples = Array(body["sampleDependents"]).filter_map do |entry|
      key = entry["versionKey"]
      next unless key.is_a?(Hash) && key["name"].present? && key["version"].present?

      { module: key["name"].to_s, version: key["version"].to_s }
    end

    EmptyDependents.new(
      dependent_count: body["dependentCount"].to_i,
      direct_dependent_count: body["directDependentCount"].to_i,
      indirect_dependent_count: body["indirectDependentCount"].to_i,
      sample_dependents: samples
    )
  rescue Faraday::Error, JSON::ParserError
    empty_dependents
  end

  private

  def empty_dependents
    EmptyDependents.new(dependent_count: 0, direct_dependent_count: 0, indirect_dependent_count: 0, sample_dependents: [])
  end
end
