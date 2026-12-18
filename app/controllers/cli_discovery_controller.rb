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
    include_gaps = params[:include_gaps] == "true"
    discovery = { **library.runner_package, default_branch: producer.default_branch, consumers: [] }
    discovery[:gaps] = [] if include_gaps
    library.cli_consumers_visible_to(visible, include_gaps:).each do |consumer|
      repo = consumer.repository
      next if params[:consumer].present? && !repo.full_name.casecmp?(params[:consumer].to_s)

      target = { repository: repo.full_name, lockfile: consumer.lockfile }
      if consumer.enabled?
        discovery[:consumers] << { **target, default_branch: repo.default_branch, command: consumer.command_arguments, framework: consumer.framework }.compact
      else
        discovery[:gaps] << { **target, reason: consumer.discovery_issue? ? "unsupported_dependency" : consumer.state }
      end
    end
    render json: discovery
  end
end
