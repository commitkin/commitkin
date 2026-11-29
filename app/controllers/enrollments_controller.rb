class EnrollmentsController < ApplicationController
  include EnrollmentScoped

  def index
    ids = visible_repositories.select(:github_id)
    @gem_enrollments = Enrollment.where(producer_github_id: ids).includes(:consumer_account, :app, producer: { github_installation: :account }).order(:created_at).to_a
    owner_ids = access.administered_installations.map(&:account_id)
    @app_enrollments = Enrollment.where(consumer_github_id: ids).or(Enrollment.where(consumer_github_id: nil, consumer_account_id: owner_ids))
      .includes(:producer_account, :app, producer: { github_installation: :account }).order(:created_at).to_a
  end

  def new
    @enrollment = Enrollment.new(lockfile: Enrollment::DEFAULT_LOCKFILE)
    load_form
  end

  def create
    repository = visible_repositories.find(params.expect(:repository_id))
    access.require_admin!(repository.github_installation)
    target = params.expect(:target).strip
    enrollment = if params[:side] == "producer"
      Enrollment.invite!(repository.library || raise(ActiveRecord::RecordNotFound), target, by: Current.user)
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
    set_enrollment(params[:id])
    load_enrollment_page
  end

  def destroy
    set_enrollment(params[:id])
    repository = params[:side] == "producer" ? @producer : @apps.find { it.id == params[:repository_id] }
    raise ActiveRecord::RecordNotFound unless repository

    @enrollment.disconnect!(repository)
    redirect_to enrollments_path, status: :see_other, notice: t(".disconnected")
  end

  private

  # The gem side invites from a registered public gem; the app side requests a public gem.
  def load_form
    if (@side = params[:side] || (params[:library_id] ? "producer" : "app")) == "producer"
      @libraries = Library.where(repository: visible_repositories.where(private: false, github_installation: access.administered_installations))
        .includes(:repository).order(:name).to_a
      @selected = @libraries.find { it.id == params[:library_id] } || @libraries.first
    else
      @apps = visible_repositories.where(github_installation: access.administered_installations).includes(github_installation: :account).order(:name).to_a
    end
  end
end
