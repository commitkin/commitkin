# Loads a consumer the viewer may see. Internal consumers need the gem's repository to be visible
# too; enrolled consumers are reached through their own app.
module ConsumerScoped
  extend ActiveSupport::Concern

  private

  def set_consumer(id)
    @consumer = Consumer.visible_to(visible_repositories).includes(:enrollment, library: :repository, repository: { github_installation: :account }).find(id)
    raise ActiveRecord::RecordNotFound unless @consumer.authorized?

    @admin = access.administrator?(@consumer.repository.github_installation)
  end

  def load_consumer_page
    @verification = @consumer.latest_verification
  end
end
