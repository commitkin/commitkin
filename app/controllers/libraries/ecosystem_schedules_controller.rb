class Libraries::EcosystemSchedulesController < ApplicationController
  def create
    library = find_admin_library
    input = params.expect(ecosystem_schedule: [ :name, :cron, :ref, :mode ])
    schedule = library.ecosystem_schedules.new(input)
    if schedule.save
      redirect_to library, notice: t(".created", name: schedule.name)
    else
      redirect_to library, alert: schedule.errors.full_messages.to_sentence
    end
  end

  def destroy
    library = find_admin_library
    schedule = library.ecosystem_schedules.find(params.expect(:id))
    schedule.destroy!
    redirect_to library, notice: t(".deleted", name: schedule.name)
  end

  private

  def find_admin_library
    library = Library.where(repository: access.repositories).includes(repository: { github_installation: :account }).find(params.expect(:library_id))
    access.require_admin!(library.repository.github_installation)
    library
  end
end
