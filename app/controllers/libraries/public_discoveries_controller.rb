class Libraries::PublicDiscoveriesController < ApplicationController
  def create
    library = Library.where(repository: access.repositories).includes(repository: { github_installation: :account }).find(params[:library_id])
    access.require_admin!(library.repository.github_installation)
    raise ActiveRecord::RecordNotFound unless library.public_discovery_supported?

    symbols = params[:symbols].to_s.split(/[,\n]+/).map(&:strip).reject(&:blank?).first(10)
    if symbols.any?
      PublicGoSymbolGapJob.perform_later(library, symbols:)
      redirect_to library, notice: t(".gap_queued")
    else
      PublicGoDiscoveryJob.perform_later(library)
      redirect_to library, notice: t(".queued")
    end
  end
end
