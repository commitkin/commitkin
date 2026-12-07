require "yaml"

class RunnerRelease
  MANIFEST = Rails.root.join("vendor/runner-release/manifest.json")
  WORKFLOW_TEMPLATE = Rails.root.join("runner/assets/workflow.yml")

  def self.default_image(library)
    environment = YAML.safe_load_file(WORKFLOW_TEMPLATE).fetch("jobs").fetch("downstream").fetch("env")
    environment.fetch(library.workflow_variable("COMMITKIN_IMAGE"))
  end

  # Digests by platform for the binaries built into this deployment. Local environments reread
  # the manifest so a rebuild shows up without a restart.
  def self.digests
    @digests = nil if Rails.env.local?
    @digests ||= MANIFEST.exist? ? JSON.parse(MANIFEST.read).freeze : {}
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
