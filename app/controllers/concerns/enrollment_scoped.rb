# Works out which side of an enrollment the viewer administers. The share link must open for an
# invited owner before they install the app, so the lookup itself is unscoped; the page shows
# only installation guidance until one side is visible and administered.
module EnrollmentScoped
  extend ActiveSupport::Concern

  private

  def set_enrollment(id)
    @enrollment = Enrollment.includes(:producer_account, :consumer_account).find(id)
    @producer = visible_repositories.find_by(github_id: @enrollment.producer_github_id, private: false)
    @producer = nil if @producer && (@producer.github_installation.account_id != @enrollment.producer_account_id ||
      !access.administrator?(@producer.github_installation))
    @apps = visible_repositories.where(github_installation: GitHubInstallation.where(account_id: @enrollment.consumer_account_id))
    @apps = @apps.where(github_id: @enrollment.consumer_github_id) if @enrollment.consumer_github_id
    @apps = @apps.preload(github_installation: :account).order(:name, :id).to_a
    @apps = [] if @apps.any? && !access.administrator?(@apps.first.github_installation)
  end

  def load_enrollment_page
    return unless @producer || @apps.any?

    @public_app_name = @enrollment.public_app_name if @producer
    @can_approve = @producer && !@enrollment.producer_approved? && @producer.library.present?
    @active = @enrollment.active?
    @matches = @enrollment.consumers.where(repository: @apps).includes(:repository).to_a
  end

  def consent_options
    { lockfile: params.expect(:lockfile).strip, allow_forks: params[:allow_forks] == "1" }
  end
end
