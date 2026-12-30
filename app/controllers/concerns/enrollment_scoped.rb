# Works out which side of an enrollment the viewer administers. The share link must open for an
# invited owner before they install the app, so the lookup itself is unscoped; the page shows
# only installation guidance until one side is visible and administered.
module EnrollmentScoped
  extend ActiveSupport::Concern

  private

  def set_enrollment(id, fresh:)
    @enrollment = Enrollment.preload(:producer_account, consumer_account: :installation,
      producer: [ :library, { github_installation: :account } ], app: { github_installation: :account }).find(id)
    producer = @enrollment.producer
    if producer && access.repositories.exists?(producer.id) && @enrollment.producer_repository?(producer) &&
        access.administrator?(producer.github_installation, fresh:)
      @producer = producer
    end
    @apps = access.repositories.where(github_installation: @enrollment.consumer_account.installation)
    @apps = @apps.where(github_id: @enrollment.consumer_github_id) if @enrollment.consumer_github_id
    @apps = @apps.preload(github_installation: :account).order(:name, :id).to_a
    @apps = [] if @apps.any? && !access.administrator?(@apps.first.github_installation, fresh:)
  end

  def load_enrollment_page
    @active = @enrollment.active?
    library = @enrollment.producer&.library
    if @producer
      @public_app_name = @enrollment.public_app_name
      @can_approve = !@enrollment.producer_approved? && @producer.library.present?
      @producer_setup_recipe = SetupRecipe.latest_for_consumer_repo(library.ecosystem, @public_app_name) if library && @public_app_name
    end
    @recipes_by_consumer = {}
    return unless @active && @apps.any?

    @matches = @enrollment.consumers.where(repository: @apps).includes(repository: { github_installation: :account }).to_a
    @recipes_by_consumer = SetupRecipe.latest_by_consumer_repo(library.ecosystem, @matches.map { it.repository.full_name }) if library
  end

  def consent_options
    lockfile, allow_forks = params.expect(:lockfile, :allow_forks)
    { lockfile:, allow_forks: }
  end
end
