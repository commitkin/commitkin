# A production image without runner binaries would serve workflows that cannot download them.
# Asset precompilation runs before the binaries are copied in, so it is exempt.
Rails.application.config.after_initialize do
  if Rails.env.production? && !ENV.key?("SECRET_KEY_BASE_DUMMY") && RunnerRelease.digests.empty?
    raise "Missing #{RunnerRelease::MANIFEST}. Build the runner with bin/build-runner."
  end
end
