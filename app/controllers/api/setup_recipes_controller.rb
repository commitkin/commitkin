module API
  class SetupRecipesController < ActionController::API
    def index
      ecosystem = params[:ecosystem].to_s.strip
      if ecosystem.present? && !SetupRecipe::ECOSYSTEMS.include?(SetupRecipe.normalize_ecosystem(ecosystem))
        return render json: { error: "Unsupported ecosystem" }, status: :unprocessable_content
      end

      scope = SetupRecipe.filter_verified(ecosystem: ecosystem.presence, package: params[:package])
      render json: SetupRecipe.export_bundle(scope.limit(SetupRecipe::MAX_BUNDLE_RECIPES))
    end

    def show
      recipe = SetupRecipe.verified.includes(:dependencies).find(params[:id])
      render json: recipe.to_recipe_hash
    rescue ActiveRecord::RecordNotFound
      head :not_found
    end
  end
end
