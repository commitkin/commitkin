class CreateSetupRecipes < ActiveRecord::Migration[8.1]
  def change
    create_table :setup_recipes, id: :uuid, default: -> { "uuidv7()" } do |t|
      t.string :schema_version, null: false, default: "commitkin.setup_recipe.v1"
      t.string :ecosystem, null: false
      t.string :consumer_repo, null: false
      t.string :pinned_sha, null: false
      t.string :base_image, null: false
      t.jsonb :apt_packages, null: false, default: []
      t.jsonb :env, null: false, default: {}
      t.jsonb :setup_cmds, null: false, default: []
      t.string :test_cmd, null: false
      t.jsonb :green_tests, null: false, default: []
      t.jsonb :swap_hooks, null: false, default: {}
      t.string :immutability_sha256, null: false
      t.string :admitted_via, null: false
      t.integer :base_pass_count, null: false
      t.float :median_runtime_s, null: false
      t.datetime :verified_at, null: false
      t.timestamps
    end

    add_index :setup_recipes, "ecosystem, lower(consumer_repo), pinned_sha", unique: true,
      name: "index_setup_recipes_on_ecosystem_repo_and_sha"
    add_index :setup_recipes, "ecosystem, lower(consumer_repo), verified_at DESC",
      name: "index_setup_recipes_on_ecosystem_lower_repo_verified_at"
    add_index :setup_recipes, [ :ecosystem, :verified_at ]

    add_check_constraint :setup_recipes, "schema_version = 'commitkin.setup_recipe.v1'",
      name: "setup_recipes_schema_version"
    add_check_constraint :setup_recipes, "ecosystem IN ('npm', 'python', 'go', 'rust', 'ruby')",
      name: "setup_recipes_ecosystem"
    add_check_constraint :setup_recipes, "admitted_via IN ('deterministic', 'quarantine', 'ai_turn_1', 'ai_turn_2', 'ai_turn_3', 'manual')",
      name: "setup_recipes_admitted_via"
    add_check_constraint :setup_recipes, "base_pass_count > 0",
      name: "setup_recipes_positive_pass_count"
    add_check_constraint :setup_recipes, "median_runtime_s >= 0",
      name: "setup_recipes_non_negative_runtime"

    create_table :setup_recipe_dependencies, id: :uuid, default: -> { "uuidv7()" } do |t|
      t.references :setup_recipe, null: false, type: :uuid, foreign_key: { on_delete: :cascade }, index: false
      t.string :ecosystem, null: false
      t.string :upstream_package, null: false
      t.timestamps
    end

    add_index :setup_recipe_dependencies, [ :ecosystem, :upstream_package ],
      name: "index_setup_recipe_dependencies_on_ecosystem_and_package"
    add_index :setup_recipe_dependencies, [ :setup_recipe_id, :upstream_package ], unique: true,
      name: "index_setup_recipe_dependencies_on_recipe_and_package"

    add_check_constraint :setup_recipe_dependencies, "ecosystem IN ('npm', 'python', 'go', 'rust', 'ruby')",
      name: "setup_recipe_dependencies_ecosystem"
  end
end
