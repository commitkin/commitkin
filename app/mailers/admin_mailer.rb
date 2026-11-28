class AdminMailer < ApplicationMailer
  default to: ENV.fetch("COMMITKIN_ADMIN_EMAIL", "admin@example.invalid")

  def user_created
    @user = params[:user]
    mail(subject: "New user signed up: #{@user.name || @user.email || @user.github_id}")
  end

  def installation_created
    @installation = params[:installation]
    @account_login = @installation.account.login
    @account_type = @installation.account_type
    mail(subject: "New installation: #{@account_login} (##{@installation.github_id})")
  end
end
