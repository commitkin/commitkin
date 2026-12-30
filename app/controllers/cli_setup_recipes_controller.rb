class CLISetupRecipesController < ActionController::API
  include CLIAuthentication

  MAX_IMPORT_BYTES = 2.megabytes

  def index
    ecosystem = params[:ecosystem].to_s.strip
    if ecosystem.present? && !SetupRecipe::ECOSYSTEMS.include?(SetupRecipe.normalize_ecosystem(ecosystem))
      return render json: { error: "Unsupported ecosystem" }, status: :unprocessable_content
    end

    scope = SetupRecipe.filter_verified(ecosystem: ecosystem.presence, package: params[:package])
    render json: SetupRecipe.export_bundle(scope.limit(SetupRecipe::MAX_BUNDLE_RECIPES))
  end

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
end
