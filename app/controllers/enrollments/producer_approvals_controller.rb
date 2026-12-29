class Enrollments::ProducerApprovalsController < ApplicationController
  include EnrollmentScoped

  def create
    set_enrollment(params[:enrollment_id], fresh: true)
    raise ActiveRecord::RecordNotFound unless @producer

    @enrollment.approve_producer!(@producer, by: Current.user)
    redirect_to @enrollment, notice: t(".approved")
  end
end
