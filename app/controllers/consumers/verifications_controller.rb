class Consumers::VerificationsController < ApplicationController
  include ConsumerScoped

  before_action { set_consumer(params[:consumer_id]) }
  before_action { access.require_admin!(@consumer.repository.github_installation) }

  def create
    @consumer.verify!(params.expect(consumer: [ :command ]).fetch(:command))
    redirect_to @consumer, notice: t(".started")
  rescue ActiveRecord::RecordInvalid => error
    raise unless error.record == @consumer

    load_consumer_page
    render "consumers/show", status: :unprocessable_content
  end

  def destroy
    @consumer.disable!
    redirect_to @consumer, status: :see_other, notice: t(".disabled")
  end
end
