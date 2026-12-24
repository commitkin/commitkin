class ConsumersController < ApplicationController
  include ConsumerScoped

  def show
    set_consumer(params[:id])
    load_consumer_page(admin: access.administrator?(@consumer.repository.github_installation))
  end
end
