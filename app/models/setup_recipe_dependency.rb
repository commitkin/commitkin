class SetupRecipeDependency < ApplicationRecord
  belongs_to :setup_recipe, inverse_of: :dependencies

  normalizes :ecosystem, with: -> { SetupRecipe.normalize_ecosystem(it) }
  normalizes :upstream_package, with: -> { it.strip }

  before_validation :assign_recipe_ecosystem

  validates :ecosystem, inclusion: { in: SetupRecipe::ECOSYSTEMS }
  validates :upstream_package, presence: true, format: { with: SetupRecipe::PACKAGE_FORMAT },
    uniqueness: { scope: :setup_recipe_id }
  validate :ecosystem_matches_recipe

  private

  def assign_recipe_ecosystem
    self.ecosystem = setup_recipe.ecosystem if ecosystem.blank? && setup_recipe
  end

  def ecosystem_matches_recipe
    return unless setup_recipe && ecosystem.present?

    errors.add(:ecosystem, :invalid) unless ecosystem == setup_recipe.ecosystem
  end
end

# == Schema Information
#
# Table name: setup_recipe_dependencies
# Database name: primary
#
#  id               :uuid             not null, primary key
#  ecosystem        :string           not null
#  upstream_package :string           not null
#  created_at       :datetime         not null
#  updated_at       :datetime         not null
#  setup_recipe_id  :uuid             not null
#
# Indexes
#
#  index_setup_recipe_dependencies_on_ecosystem_and_package  (ecosystem,upstream_package)
#  index_setup_recipe_dependencies_on_recipe_and_package     (setup_recipe_id,upstream_package) UNIQUE
#
# Foreign Keys
#
#  fk_rails_...  (setup_recipe_id => setup_recipes.id) ON DELETE => cascade
#
