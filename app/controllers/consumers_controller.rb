class ConsumersController < ApplicationController
  include CoverageAccess
  before_action :load_consumer

  def update
    @consumer.verify!(params.expect(consumer: [ :command ]).fetch(:command))
    redirect_to installations_path, notice: t(".started")
  rescue ActiveRecord::RecordInvalid => error
    redirect_to installations_path, alert: error.record.errors.full_messages.to_sentence
  end

  def destroy
    @consumer.disable!
    redirect_to installations_path, status: :see_other
  end

  private

  def load_consumer
    @consumer = Consumer.where(repository: visible_repositories, library: Library.where(repository: visible_repositories)).find(params[:id])
    administer!(@consumer.repository)
  end
end
