class CLIController < ApplicationController
  allow_unauthenticated_access

  def show
    if authenticated?
      no_store
      @devices = Current.user.cli_devices
    end
    measure_page "cli"
    @digests = RunnerRelease.digests
  end

  def install
    send_file Rails.root.join("script/install.sh"), type: "text/plain", disposition: "inline"
  end
end
