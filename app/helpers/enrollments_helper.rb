module EnrollmentsHelper
  # Names the app side as far as the package maintainer may know it: a public app by name, a private
  # app only by its owner, and an unanswered invitation by the owner it was sent to.
  def enrollment_app_label(enrollment)
    owner = enrollment.consumer_account.login
    if enrollment.consented_public? && enrollment.app && !enrollment.app.private? then enrollment.app.full_name
    elsif enrollment.consumer_approved? then t("enrollments.labels.private_app", owner:)
    else t("enrollments.labels.invited", owner:)
    end
  end

  # The app maintainer knows their own app; an owner invitation has no app until they choose one.
  def enrollment_entry_label(enrollment, side:)
    app = side == :producer ? enrollment_app_label(enrollment) : enrollment.app&.full_name || enrollment.consumer_account.login
    t("enrollments.labels.entry", app:, package: enrollment.producer_full_name)
  end
end
