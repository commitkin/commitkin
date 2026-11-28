class RunnerRelease
  def self.digests
    JSON.parse(Rails.root.join("vendor/runner-release/manifest.json").read)
  end

  def self.serve(env)
    params = env.fetch("action_dispatch.request.path_parameters")
    path = "/#{params.fetch(:digest)}/commitkin-#{params.fetch(:platform)}"
    files = Rack::Files.new(Rails.root.join("storage/runner-releases"), {
      "cache-control" => "public, max-age=31536000, immutable",
      "content-disposition" => 'attachment; filename="commitkin"'
    }, "application/octet-stream")
    files.call(env.merge("PATH_INFO" => path))
  end
end
