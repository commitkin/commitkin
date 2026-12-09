class PosthogClient
  def initialize(ingestion_host:, project_token:, api_host:, project_id:, person_api_key:)
    @ingestion = connection(ingestion_host)
    @api = connection(api_host)
    @project_token = project_token
    @project_id = project_id
    @person_api_key = person_api_key
  end

  def capture(id:, name:, distinct_id:, properties:, timestamp:)
    @ingestion.post("/i/v0/e/", { api_key: @project_token, uuid: id, event: name, timestamp: timestamp.iso8601(6),
      properties: properties.merge(distinct_id:, "$geoip_disable" => true) })
  end

  def delete_people(distinct_ids)
    raise ArgumentError, "PostHog person API key is missing" if @person_api_key.blank?

    distinct_ids.each_slice(1000) do |ids|
      response = @api.post("/api/projects/#{@project_id}/persons/bulk_delete/",
        { distinct_ids: ids, delete_events: true }, { "Authorization" => "Bearer #{@person_api_key}" })
      raise Faraday::ServerError, "PostHog reported a partial deletion" if response.body.fetch("deletion_errors").any?
    end
  end

  private

  def connection(host)
    Faraday.new(url: host, request: { timeout: 4, open_timeout: 2 }) do |f|
      f.request :json
      f.response :raise_error, include_request: false
      f.response :json
    end
  end
end
