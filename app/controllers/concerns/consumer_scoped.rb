# Loads an authorized consumer the viewer may see. Internal consumers need the package's repository to
# be visible too; enrolled consumers are reached through their own app.
module ConsumerScoped
  extend ActiveSupport::Concern

  private

  def set_consumer(id)
    @consumer = Consumer.visible_to(access.repositories).authorized
      .includes(:enrollment, library: :repository, repository: { github_installation: :account }).find(id)
  end

  def load_consumer_page(admin:)
    @admin = admin
    @repository_name = @consumer.repository.full_name
    @default_image = RunnerRelease.default_image(@consumer.library)
    @verification = @consumer.latest_verification
    @setup_recipe = SetupRecipe.verified.for_ecosystem(@consumer.library.ecosystem)
      .for_consumer_repo(@repository_name).includes(:dependencies).first
  end
end
