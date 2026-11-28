class ApplicationMailer < ActionMailer::Base
  default from: ENV.fetch("COMMITKIN_MAIL_FROM", "Commitkin <noreply@example.invalid>")
  layout "mailer"
end
