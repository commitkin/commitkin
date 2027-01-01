class LibrariesController < ApplicationController
  def index
    @libraries = Library.where(repository: access.repositories).includes(repository: { github_installation: :account }).order(:name).to_a
    @installed = @libraries.any? || access.installations.any?
    @coverage = Library.coverage(@libraries)
    @latest_verdicts = if @libraries.any?
      Comparison.verdicts(Comparison.where(library: @libraries).latest_per_library.to_a).transform_keys(&:library_id)
    else
      {}
    end
  end

  def show
    @library = Library.where(repository: access.repositories).includes(repository: { github_installation: :account }).find(params[:id])
    @admin = access.administrator?(@library.repository.github_installation)
    @consumers = @library.consumers.where(enrollment_id: nil, repository: access.repositories)
      .eager_load(:repository).preload(repository: { github_installation: :account }).order("repositories.name", :lockfile).to_a
    @enrollments = if @admin
      @library.repository.producer_enrollments.includes(:consumer_account, app: { github_installation: :account }).order(:created_at).to_a
    else
      []
    end
    @enrollment_statuses = Enrollment.statuses(@enrollments)
    @public_suggestions = if @library.public_discovery_supported?
      enrolled_names = @library.repository.producer_enrollments.includes(app: { github_installation: :account })
        .filter_map { it.app&.full_name&.downcase }.to_set
      consumer_names = @library.consumers.includes(repository: { github_installation: :account })
        .map { it.repository.full_name.downcase }.to_set
      excluded = enrolled_names | consumer_names
      @library.public_consumer_suggestions.active.reject { excluded.include?(it.repository_full_name.downcase) }
    else
      []
    end
    @comparisons = @library.comparisons.order(created_at: :desc).limit(10).to_a
    @verdicts = Comparison.verdicts(@comparisons)
    @ecosystem_suites = @library.ecosystem_suites.ordered.to_a
    @ecosystem_schedules = @library.ecosystem_schedules.order(:name).to_a
    @notification_channels = @admin ? @library.notification_channels.order(:name).to_a : []
    @checklist = @library.setup_checklist
    @setup_recipes = SetupRecipe.verified.for_upstream(@library.ecosystem, @library.name).preload(:dependencies).to_a
    consumer_repos = @consumers.map { it.repository.full_name } +
      @enrollments.filter_map { it.app&.full_name } +
      @public_suggestions.map(&:repository_full_name)
    @recipes_by_consumer = SetupRecipe.latest_by_consumer_repo(@library.ecosystem, consumer_repos)
  end

  def new
    @library = Library.new
    @repositories = registrable_repositories
  end

  def create
    input = params.expect(library: [ :repository_id, :name, :manifest_path, :ecosystem ])
    # Building a has_one replaces, and destroys, an existing package, so a registered repository is not found.
    repository = access.repositories.where.missing(:library).find(input.fetch(:repository_id))
    access.require_admin!(repository.github_installation)
    @library = repository.build_library(input.except(:repository_id))
    if @library.register
      AnalyticsCounter.measure { @library.create_pending_first_check_count! } if count_analytics?
      @library.discover
      redirect_to @library, notice: t(".saved")
    else
      @repositories = registrable_repositories
      render :new, status: :unprocessable_content
    end
  end

  private

  def registrable_repositories
    access.repositories.where(github_installation: access.administered_installations).where.missing(:library)
      .includes(github_installation: :account).order(:name).to_a
  end
end
