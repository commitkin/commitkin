class AllowMicroSliceInSetupRecipes < ActiveRecord::Migration[8.1]
  def change
    # Widening an existing enum check constraint on a small table; replace atomically.
    safety_assured do
      remove_check_constraint :setup_recipes,
        "admitted_via IN ('deterministic', 'quarantine', 'ai_turn_1', 'ai_turn_2', 'ai_turn_3', 'manual')",
        name: "setup_recipes_admitted_via"

      add_check_constraint :setup_recipes,
        "admitted_via IN ('deterministic', 'quarantine', 'micro_slice', 'ai_turn_1', 'ai_turn_2', 'ai_turn_3', 'manual')",
        name: "setup_recipes_admitted_via"
    end
  end
end
