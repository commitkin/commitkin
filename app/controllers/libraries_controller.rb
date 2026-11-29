class LibrariesController < ApplicationController
  def create
    input = params.expect(library: [ :repository_id, :name, :gemspec_path ])
    repo = visible_repositories.find(input.fetch(:repository_id))
    access.require_admin!(repo.github_installation)
    library = repo.libraries.build(input.except(:repository_id))
    if library.save
      library.discover
      redirect_to installations_path, notice: t(".saved")
    else
      redirect_to installations_path, alert: library.errors.full_messages.to_sentence
    end
  end
end
