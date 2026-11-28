class RunnerDownloadsController < ApplicationController
  allow_unauthenticated_access

  def index
    @digests = RunnerRelease.digests
    render "runner/downloads"
  end
end
