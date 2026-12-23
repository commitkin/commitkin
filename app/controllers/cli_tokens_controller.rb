class CLITokensController < ApplicationController
  # The token appears once in this response and is never stored in plain text.
  def create
    no_store
    token = Current.user.rotate_cli_token!
    respond_to do |format|
      format.turbo_stream { render turbo_stream: turbo_stream.replace("cli_token", partial: "cli/token", locals: { user: Current.user, token: }) }
      format.html do
        @digests = RunnerRelease.digests
        @devices = Current.user.cli_devices
        @token = token
        render "cli/show", status: :created
      end
    end
  end

  def destroy
    Current.user.update!(cli_token_digest: nil)
    redirect_to cli_path, status: :see_other, notice: t(".revoked")
  end
end
