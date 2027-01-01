class Libraries::EcosystemImportsController < ApplicationController
  def create
    library = Library.where(repository: access.repositories).includes(repository: { github_installation: :account }).find(params.expect(:library_id))
    access.require_admin!(library.repository.github_installation)

    result = Library::EcosystemImport.new(library).import_yaml!(params.expect(:config_yaml))
    redirect_to library, notice: t(".imported", count: result[:suites].size)
  rescue Library::EcosystemImport::InvalidConfig => error
    redirect_to library, alert: error.message
  end
end
