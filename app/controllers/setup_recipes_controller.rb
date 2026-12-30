class SetupRecipesController < ApplicationController
  allow_unauthenticated_access

  def index
    @ecosystem = normalized_ecosystem_filter
    @package = params[:package].to_s.strip.presence
    @ecosystem_counts = SetupRecipe.verified.group(:ecosystem).count
    @total_count = @ecosystem_counts.values.sum
    @setup_recipes = SetupRecipe.filter_verified(ecosystem: @ecosystem, package: @package).limit(100).to_a
  end

  def show
    @setup_recipe = SetupRecipe.verified.includes(:dependencies).find(params[:id])
    @canonical_json = JSON.pretty_generate(@setup_recipe.to_recipe_hash)
  end

  private

  def normalized_ecosystem_filter
    candidate = SetupRecipe.normalize_ecosystem(params[:ecosystem])
    candidate if SetupRecipe::ECOSYSTEMS.include?(candidate)
  end
end
