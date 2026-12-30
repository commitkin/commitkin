require "test_helper"

class SetupRecipesControllerTest < ActionDispatch::IntegrationTest
  test "index renders verified recipes with ecosystem and upstream package filters" do
    go_recipe = create(:setup_recipe, ecosystem: "go", consumer_repo: "homeport/dyff",
      upstream_packages: [ "github.com/spf13/pflag", "github.com/spf13/cobra" ],
      base_pass_count: 14, median_runtime_s: 17.4)
    npm_recipe = create(:setup_recipe, ecosystem: "npm", consumer_repo: "webpack/postcss-loader",
      upstream_packages: [ "postcss" ], base_pass_count: 9, median_runtime_s: 17.1)

    get setup_recipes_path
    assert_response :success
    assert_select "h1", I18n.t("setup_recipes.index.title")
    assert_select "a[href=?]", setup_recipe_path(go_recipe), text: "homeport/dyff"
    assert_select "a[href=?]", setup_recipe_path(npm_recipe), text: "webpack/postcss-loader"
    assert_includes response.body, "github.com/spf13/cobra"

    get setup_recipes_path(ecosystem: "npm", package: "postcss")
    assert_response :success
    assert_select "a[href=?]", setup_recipe_path(npm_recipe), text: "webpack/postcss-loader"
    assert_select "a[href=?]", setup_recipe_path(go_recipe), count: 0
  end

  test "show renders verification metadata, upstream packages, and safely escapes command output" do
    recipe = create(:setup_recipe,
      ecosystem: "python",
      consumer_repo: "jazzband/tablib",
      upstream_packages: [ "tabulate", "pyyaml" ],
      test_cmd: "pytest -k '<script>alert(1)</script>'",
      green_tests: [ "tests/test_tablib.py" ],
      admitted_via: "ai_turn_2")

    get setup_recipe_path(recipe)
    assert_response :success
    assert_select "h1", "jazzband/tablib"
    assert_includes response.body, recipe.immutability_sha256
    assert_includes response.body, "tabulate"
    assert_includes response.body, "pyyaml"
    assert_not_includes response.body, "<script>alert(1)</script>"
    assert_includes response.body, "&lt;script&gt;alert(1)&lt;/script&gt;"
  end

  test "show returns not found for unknown recipe" do
    get setup_recipe_path(SecureRandom.uuid)
    assert_response :not_found
  end
end
