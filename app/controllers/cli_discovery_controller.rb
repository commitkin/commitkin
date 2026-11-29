class CLIDiscoveryController < ActionController::API
  include ActionController::HttpAuthentication::Token::ControllerMethods

  rescue_from(User::Access::Expired) { head :unauthorized }

  def show
    response.headers["Cache-Control"] = "no-store"
    user = authenticate_with_http_token { |token, _options| User.for_cli_token(token) }
    return head :unauthorized unless user

    visible = user.access.repositories.includes(github_installation: :account)
    producer = visible.where("LOWER(repositories.name) = ?", params[:producer].to_s.split("/").last.to_s.downcase)
      .detect { |repo| repo.full_name.casecmp?(params[:producer].to_s) }
    return head :not_found unless producer

    library = producer.library or return head :not_found
    entries = library.verified_consumers_visible_to(visible).filter_map do |consumer|
      repo = consumer.repository
      next if params[:consumer].present? && !repo.full_name.casecmp?(params[:consumer].to_s)

      { repository: repo.full_name, default_branch: repo.default_branch, lockfile: consumer.lockfile, command: Shellwords.split(consumer.command) }
    end
    render json: { gem: library.name, gemspec: library.gemspec_path, default_branch: producer.default_branch, consumers: entries }
  end
end
