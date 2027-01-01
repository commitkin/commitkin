class Libraries::NotificationChannelsController < ApplicationController
  def create
    library = find_admin_library
    input = params.expect(notification_channel: [ :name, :webhook_url ])
    channel = library.notification_channels.new(input.merge(kind: "discord"))
    if channel.save
      redirect_to library, notice: t(".created", name: channel.name)
    else
      redirect_to library, alert: channel.errors.full_messages.to_sentence
    end
  end

  def destroy
    library = find_admin_library
    channel = library.notification_channels.find(params.expect(:id))
    channel.destroy!
    redirect_to library, notice: t(".deleted", name: channel.name)
  end

  private

  def find_admin_library
    library = Library.where(repository: access.repositories).includes(repository: { github_installation: :account }).find(params.expect(:library_id))
    access.require_admin!(library.repository.github_installation)
    library
  end
end
