module API
  class SetupRecipesController < ActionController::API
    include SetupRecipeBundleListing

    def show
      recipe = SetupRecipe.verified.preload(:dependencies).find(params.expect(:id))
      render json: recipe.to_recipe_hash
    end
  end
end
