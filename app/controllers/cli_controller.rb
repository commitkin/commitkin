class CLIController < ApplicationController
  allow_unauthenticated_access

  def show
    @digests = RunnerRelease.digests
  end
end
