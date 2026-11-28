class CliTokensController < ApplicationController
  def create
    response.headers["Cache-Control"] = "no-store"
    @token = Current.user.rotate_cli_token!
    render :create, status: :created
  end

  def destroy
    Current.user.update!(cli_token_digest: nil)
    redirect_to installations_path, status: :see_other, notice: t(".revoked")
  end
end
