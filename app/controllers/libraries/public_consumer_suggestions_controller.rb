class Libraries::PublicConsumerSuggestionsController < ApplicationController
  def destroy
    library = Library.where(repository: access.repositories).includes(repository: { github_installation: :account }).find(params[:library_id])
    access.require_admin!(library.repository.github_installation)
    suggestion = library.public_consumer_suggestions.find(params[:id])
    suggestion.dismiss!
    redirect_to library, status: :see_other, notice: t(".dismissed")
  end
end
