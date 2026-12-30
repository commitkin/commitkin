class SetupRecipesController < ApplicationController
  allow_unauthenticated_access

  def index
    raw_ecosystem = params.expect(:ecosystem) if params[:ecosystem].present?
    @ecosystem = SetupRecipe.supported_ecosystem(raw_ecosystem) if raw_ecosystem
    @package = params.expect(:package).strip.presence if params[:package].present?
    @ecosystem_counts = SetupRecipe.verified.group(:ecosystem).count
    @total_count = @ecosystem_counts.values.sum
    @setup_recipes = SetupRecipe.filter_verified(ecosystem: @ecosystem, package: @package).limit(100).to_a
  end

  def show
    @setup_recipe = SetupRecipe.verified.preload(:dependencies).find(params.expect(:id))
    @canonical_json = JSON.pretty_generate(@setup_recipe.to_recipe_hash)
  end
end
