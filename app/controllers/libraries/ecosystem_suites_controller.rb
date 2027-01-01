class Libraries::EcosystemSuitesController < ApplicationController
  def create
    library = find_admin_library
    input = params.expect(ecosystem_suite: [ :name, :repository_full_name, :branch, :runtime, :package_manager, :timeout_minutes ])
    suite = library.ecosystem_suites.new(input)
    if (test_cmd = params.dig(:ecosystem_suite, :test_command).to_s.strip).present?
      suite.config = { "test" => [ test_cmd ] }
    end
    if suite.save
      redirect_to library, notice: t(".created", name: suite.name)
    else
      redirect_to library, alert: suite.errors.full_messages.to_sentence
    end
  end

  def destroy
    library = find_admin_library
    suite = library.ecosystem_suites.find(params.expect(:id))
    suite.destroy!
    redirect_to library, notice: t(".deleted", name: suite.name)
  end

  private

  def find_admin_library
    library = Library.where(repository: access.repositories).includes(repository: { github_installation: :account }).find(params.expect(:library_id))
    access.require_admin!(library.repository.github_installation)
    library
  end
end
