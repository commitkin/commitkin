class Libraries::EcosystemRunsController < ApplicationController
  def create
    library = Library.where(repository: access.repositories).includes(repository: { github_installation: :account }).find(params.expect(:library_id))
    access.require_admin!(library.repository.github_installation)

    suite_names = Array(params[:suite_names]).map(&:to_s).reject(&:blank?).presence
    comparison = library.trigger_ecosystem_run!(
      trigger: :manual,
      ref: params[:ref].to_s.strip.presence,
      mode: params[:mode].to_s.in?(%w[single differential]) ? params[:mode] : "single",
      suite_names:,
      triggered_by_login: Current.user.login
    )
    redirect_to comparison, notice: t(".queued")
  rescue Library::InvalidEcosystemRun
    redirect_to library, alert: t(".invalid")
  end
end
