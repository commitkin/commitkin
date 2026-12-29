require "uri"

# Client for supported deps.dev v3 Go package-version and project metadata endpoints.
class DepsDevClient
  DEFAULT_HOST = "https://api.deps.dev"
  USER_AGENT = "Commitkin"
  GITHUB_PROJECT = %r{\Agithub\.com/([A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+)\z}i

  ProjectMetadata = Data.define(:source_repo, :stars_count, :forks_count, :scorecard_score)

  def initialize(host: DEFAULT_HOST, connection: nil)
    @connection = connection || Faraday.new(url: host, request: { open_timeout: 3, timeout: 10 }, headers: { "User-Agent" => USER_AGENT }) do |f|
      f.response :json
    end
  end

  def module_metadata(module_path, version)
    return empty_metadata if module_path.blank? || version.blank?

    project_id = source_project_id(module_path, version)
    return empty_metadata if project_id.blank?

    source_repo = GITHUB_PROJECT.match(project_id)&.[](1)&.downcase
    project = fetch_project(project_id)
    ProjectMetadata.new(
      source_repo:,
      stars_count: project["starsCount"].to_i,
      forks_count: project["forksCount"].to_i,
      scorecard_score: project.dig("scorecard", "overallScore").to_f
    )
  rescue Faraday::Error, JSON::ParserError
    empty_metadata
  end

  private

  def source_project_id(module_path, version)
    encoded_module = URI.encode_www_form_component(module_path)
    encoded_version = URI.encode_www_form_component(version)
    response = @connection.get("/v3/systems/go/packages/#{encoded_module}/versions/#{encoded_version}")
    return nil unless response.success? && response.body.is_a?(Hash)

    related = Array(response.body["relatedProjects"]).find do |entry|
      entry.is_a?(Hash) && entry["relationType"] == "SOURCE_REPO" && entry.dig("projectKey", "id").present?
    end
    related&.dig("projectKey", "id").presence
  end

  def fetch_project(project_id)
    response = @connection.get("/v3/projects/#{URI.encode_www_form_component(project_id)}")
    response.success? && response.body.is_a?(Hash) ? response.body : {}
  rescue Faraday::Error, JSON::ParserError
    {}
  end

  def empty_metadata
    ProjectMetadata.new(source_repo: nil, stars_count: 0, forks_count: 0, scorecard_score: 0.0)
  end
end
