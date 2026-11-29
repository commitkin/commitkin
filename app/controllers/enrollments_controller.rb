class EnrollmentsController < ApplicationController
  before_action :load_enrollment, except: :create
  rescue_from ActiveRecord::RecordInvalid do |error|
    raise error unless error.record.is_a?(Enrollment)
    redirect_to installations_path, alert: error.record.errors.full_messages.to_sentence
  end

  def create
    repo = visible_repositories.find(params.expect(:repository_id))
    access.require_admin!(repo.github_installation)
    target = params.expect(:target).strip
    enrollment = if params[:side] == "producer"
      Enrollment.invite!(repo.libraries.first!, target)
    else
      Enrollment.request!(repo, target, **consumer_options)
    end
    redirect_to enrollment
  rescue Octokit::NotFound
    redirect_to installations_path, alert: t("enrollments.unavailable")
  end

  def show
    @apps = @apps.preload(github_installation: :account).order(:name, :id).to_a
    @disconnect_app = @apps.first
    return unless @producer || @disconnect_app
    @public_app_name = @enrollment.public_app_name if @producer
    @can_approve = @producer && !@enrollment.producer_approved? && @producer.libraries.exists?
    @active = @enrollment.active?
    @matches = @enrollment.consumers.where(repository: @apps).includes(:repository).load
    @setup = Execution.where(compatibility_run: nil, consumer: @matches).order(created_at: :desc).group_by(&:consumer_id).transform_values(&:first)
  end

  def update
    enrollment = if params[:side] == "producer"
      raise ActiveRecord::RecordNotFound unless @producer
      @enrollment.approve_producer!(@producer)
    else
      @enrollment.approve_consumer!(@apps.find(params.expect(:repository_id)), **consumer_options)
    end
    redirect_to enrollment
  end

  def destroy
    repo = params[:side] == "producer" ? @producer : @apps.find(params.expect(:repository_id))
    raise ActiveRecord::RecordNotFound unless repo
    @enrollment.disconnect!(repo)
    redirect_to installations_path, status: :see_other
  end

  private

  # The share link must open for an invited owner before they install the app, so the lookup is
  # unscoped. The page shows only installation guidance until one side is visible and administered.
  def load_enrollment
    @enrollment = Enrollment.find(params[:id])
    @producer = visible_repositories.find_by(github_id: @enrollment.producer_github_id, private: false)
    @producer = nil if @producer && @producer.github_installation.account.github_id != @enrollment.producer_owner_id
    @apps = visible_repositories.where(github_installation: GitHubInstallation.for_github_owner(@enrollment.consumer_owner_id))
    @apps = @apps.where(github_id: @enrollment.consumer_github_id) if @enrollment.consumer_github_id
    @producer = nil if @producer && !access.administrator?(@producer.github_installation)
    first_app = @apps.first
    @apps = @apps.none if first_app && !access.administrator?(first_app.github_installation)
  end

  def consumer_options
    { lockfile: params.expect(:lockfile).strip, allow_forks: params[:allow_forks] == "1" }
  end
end
