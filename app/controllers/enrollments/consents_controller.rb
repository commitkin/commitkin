class Enrollments::ConsentsController < ApplicationController
  include EnrollmentScoped

  def update
    set_enrollment(params[:enrollment_id], fresh: true)
    repository_id = params.expect(:repository_id)
    app = @apps.find { it.id == repository_id } or raise ActiveRecord::RecordNotFound
    enrollment = @enrollment.approve_consumer!(app, by: Current.user, **consent_options)
    redirect_to enrollment, notice: t(".saved")
  rescue ActiveRecord::RecordInvalid => error
    raise unless error.record.is_a?(Enrollment)

    @enrollment = error.record
    load_enrollment_page
    render "enrollments/show", status: :unprocessable_content
  end
end
