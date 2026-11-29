class LibrariesController < ApplicationController
  def index
    @libraries = Library.where(repository: visible_repositories).includes(repository: { github_installation: :account }).order(:name).to_a
    @installed = access.installations.any?
    @coverage = Consumer.where(library: @libraries).group(:library_id, :state).count
    latest = Comparison.where(library: @libraries).select("DISTINCT ON (comparisons.library_id) comparisons.*")
      .order(:library_id, created_at: :desc).to_a
    @latest_verdicts = Comparison.verdicts(latest).transform_keys(&:library_id)
  end

  def show
    @library = Library.where(repository: visible_repositories).includes(repository: { github_installation: :account }).find(params[:id])
    @admin = access.administrator?(@library.repository.github_installation)
    @consumers = @library.consumers.where(enrollment_id: nil).includes(:repository).order(:lockfile).sort_by { [ it.repository.name, it.lockfile ] }
    @verifications = Execution.verification.where(consumer: @consumers).order(created_at: :desc).group_by(&:consumer_id).transform_values(&:first)
    @enrollments = @library.repository.producer_enrollments.includes(:consumer_account, :app).order(:created_at)
    @comparisons = @library.comparisons.order(created_at: :desc).limit(10).to_a
    @verdicts = Comparison.verdicts(@comparisons)
    @checklist = checklist
  end

  def new
    @library = Library.new
    @repositories = registrable_repositories
  end

  def create
    input = params.expect(library: [ :repository_id, :name, :gemspec_path ])
    # Building a has_one replaces, and destroys, an existing gem, so a registered repository is not found.
    repository = visible_repositories.where.missing(:library).find(input.fetch(:repository_id))
    access.require_admin!(repository.github_installation)
    @library = repository.build_library(input.except(:repository_id))
    if @library.save
      @library.discover
      redirect_to @library, notice: t(".saved")
    else
      @repositories = registrable_repositories
      render :new, status: :unprocessable_content
    end
  end

  private

  def registrable_repositories
    visible_repositories.where(github_installation: access.administered_installations).where.missing(:library)
      .includes(github_installation: :account).order(:name).to_a
  end

  def checklist
    installed = @library.repository.github_installation.repositories.active.where.not(id: @library.repository_id).exists?
    found = @library.consumers.exists?
    verified = @library.consumers.enabled.exists?
    { install: installed, discover: found, verify: verified }
  end
end
