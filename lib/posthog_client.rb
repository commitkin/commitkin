class PosthogClient
  def initialize(ingestion_host:, project_token:)
    @project_token = project_token
    @ingestion = Faraday.new(url: ingestion_host, request: { timeout: 4, open_timeout: 2 }) do |f|
      f.request :json
      f.response :raise_error, include_request: false
    end
  end

  def capture(id:, name:, timestamp:, properties:)
    @ingestion.post("/i/v0/e/", { api_key: @project_token, uuid: id, event: name, timestamp: timestamp.iso8601,
      properties: properties.merge(distinct_id: "commitkin-daily-totals", "$process_person_profile" => false, "$geoip_disable" => true) })
  end
end
