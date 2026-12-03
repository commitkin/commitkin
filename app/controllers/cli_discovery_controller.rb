class CLIDiscoveryController < ActionController::API
  include ActionController::HttpAuthentication::Token::ControllerMethods

  rescue_from(User::Access::Expired) { head :unauthorized }

  def show
    no_store
    user = authenticate_with_http_token { |token, _options| User.for_cli_token(token) }
    return head :unauthorized unless user

    visible = user.access.repositories
    producer = visible.find_by_full_name(params.expect(:producer)) or return head :not_found

    library = producer.library or return head :not_found
    entries = library.verified_consumers_visible_to(visible).filter_map do |consumer|
      repo = consumer.repository
      next if params[:consumer].present? && !repo.full_name.casecmp?(params[:consumer].to_s)

      { repository: repo.full_name, default_branch: repo.default_branch, lockfile: consumer.lockfile, command: consumer.command_arguments, framework: consumer.framework }.compact
    end
    render json: { **library.runner_package, default_branch: producer.default_branch, consumers: entries }
  end
end
