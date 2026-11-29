module EnrollmentsHelper
  # Names the app side as far as the gem maintainer may know it: a public app by name, a private
  # app only by its owner, and an unanswered invitation by the owner it was sent to.
  def enrollment_app_label(enrollment)
    owner = enrollment.consumer_account.login
    if enrollment.consented_public? && enrollment.app then enrollment.app.full_name
    elsif enrollment.consumer_approved? then t("enrollments.labels.private_app", owner:)
    else t("enrollments.labels.invited", owner:)
    end
  end
end
