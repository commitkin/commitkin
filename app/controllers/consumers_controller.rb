class ConsumersController < ApplicationController
  before_action :load_consumer

  def update
    @consumer.verify!(params.expect(consumer: [ :command ]).fetch(:command))
    redirect_to @consumer.enrollment || installations_path, notice: t(".started")
  rescue ActiveRecord::RecordInvalid => error
    redirect_to installations_path, alert: error.record.errors.full_messages.to_sentence
  end

  def destroy
    @consumer.disable!
    redirect_to installations_path, status: :see_other
  end

  private

  def load_consumer
    consumers = Consumer.where(repository: visible_repositories)
    @consumer = consumers.where(library: Library.where(repository: visible_repositories)).or(consumers.where.not(enrollment_id: nil)).find(params[:id])
    raise ActiveRecord::RecordNotFound unless @consumer.authorized?
    access.require_admin!(@consumer.repository.github_installation)
  end
end
