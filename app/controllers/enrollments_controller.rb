class EnrollmentsController < ApplicationController
  include EnrollmentScoped

  def index
    repositories = { github_installation: :account }
    administered_repos = access.repositories.where(github_installation: access.administered_installations)
    @producer_enrollments = Enrollment.where(producer: administered_repos)
      .includes(:consumer_account, app: repositories, producer: repositories).order(:created_at).to_a
    owner_ids = access.administered_installations.map(&:account_id)
    @app_enrollments = Enrollment.where(app: access.repositories).or(Enrollment.where(consumer_github_id: nil, consumer_account_id: owner_ids))
      .includes(:producer_account, :consumer_account, app: repositories, producer: repositories).order(:created_at).to_a
    @statuses = Enrollment.statuses(@producer_enrollments + @app_enrollments)
  end

  def new
    @enrollment = Enrollment.new
    load_form
  end

  def create
    producer = params[:side] == "producer"
    repositories = access.repositories.preload(github_installation: :account)
    repositories = repositories.eager_load(:library).where.associated(:library) if producer
    repository = repositories.find(params.expect(:repository_id))
    access.require_admin!(repository.github_installation)
    target = params.expect(:target)
    enrollment = if producer
      Enrollment.invite!(repository.library, target, by: Current.user)
    else
      Enrollment.request!(repository, target, by: Current.user, **consent_options)
    end
    redirect_to enrollment
  rescue ActiveRecord::RecordInvalid => error
    raise unless error.record.is_a?(Enrollment)

    @enrollment = error.record
    load_form
    render :new, status: :unprocessable_content
  end

  def show
    set_enrollment(params[:id], fresh: false)
    load_enrollment_page
  end

  def destroy
    set_enrollment(params[:id], fresh: true)
    repository = params[:side] == "producer" ? @producer : @apps.find { it.id == params[:repository_id] }
    raise ActiveRecord::RecordNotFound unless repository

    @enrollment.disconnect!(repository)
    redirect_to enrollments_path, status: :see_other, notice: t(".disconnected")
  end

  private

  # The package side invites from a registered public package; the app side requests a public package. A
  # re-rendered form keeps what was submitted.
  def load_form
    @target = params[:target]
    if (@side = params[:side] || (params[:library_id] ? "producer" : "app")) == "producer"
      @libraries = Library.where(repository: access.repositories.where(private: false, github_installation: access.administered_installations))
        .includes(:repository).order(:name).to_a
      @selected = @libraries.find { it.id == params[:library_id] } || @libraries.first
    else
      @apps = access.repositories.where(github_installation: access.administered_installations).includes(github_installation: :account).order(:name).to_a
      @selected = @apps.find { it.id == params[:repository_id] }
      @enrollment.assign_attributes(params.permit(:lockfile, :allow_forks))
    end
  end
end
