class Consumers::VerificationsController < ApplicationController
  include ConsumerScoped

  before_action { set_consumer(params[:consumer_id]) }
  before_action { access.require_admin!(@consumer.repository.github_installation) }

  def create
    input = params.expect(consumer: [ :command, :framework ])
    @consumer.verify!(input.fetch(:command), framework: input[:framework])
    redirect_to @consumer, notice: t(".started")
  rescue ActiveRecord::RecordInvalid => error
    raise unless error.record == @consumer

    load_consumer_page(admin: true)
    render "consumers/show", status: :unprocessable_content
  end

  def destroy
    @consumer.disable!
    redirect_to @consumer, status: :see_other, notice: t(".disabled")
  end
end
