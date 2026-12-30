class SetupRecipeDependency < ApplicationRecord
  belongs_to :setup_recipe, inverse_of: :dependencies

  before_validation :normalize_fields

  validates :ecosystem, inclusion: { in: SetupRecipe::ECOSYSTEMS }
  validates :upstream_package, presence: true, format: { with: SetupRecipe::PACKAGE_FORMAT },
    uniqueness: { scope: :setup_recipe_id }
  validate :ecosystem_matches_recipe

  private

  def normalize_fields
    self.ecosystem = SetupRecipe.normalize_ecosystem(ecosystem.presence || setup_recipe&.ecosystem)
    self.upstream_package = upstream_package.to_s.strip if upstream_package.present?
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
