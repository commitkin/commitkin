class CLISetupRecipesController < ActionController::API
  include CLIAuthentication
  include SetupRecipeBundleListing

  MAX_IMPORT_BYTES = 2.megabytes

  before_action :require_recipe_publisher, only: :create

  def create
    raw_body = request.raw_post
    return head :content_too_large if raw_body.bytesize > MAX_IMPORT_BYTES

    result = SetupRecipe.import_bundle!(raw_body)
    render json: {
      schema_version: result[:schema_version],
      created_count: result[:created_count],
      updated_count: result[:updated_count],
      recipes: result[:recipes].map(&:to_recipe_hash)
    }, status: result[:created_count].positive? ? :created : :ok
  rescue SetupRecipe::InvalidBundle, ActiveRecord::RecordInvalid => e
    render json: { error: e.message }, status: :unprocessable_content
  end

  private

  def require_recipe_publisher
    return if Rails.configuration.x.setup_recipe_publisher_github_ids.include?(@cli_session.user.github_id.to_s)

    head :forbidden
  end
end
