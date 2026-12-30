require "test_helper"

module API
  class SetupRecipesControllerTest < ActionDispatch::IntegrationTest
    test "index returns a portable commitkin.setup_recipe.v1 bundle filtered by ecosystem and package" do
      create(:setup_recipe, ecosystem: "rust", consumer_repo: "1Password/typeshare",
        upstream_packages: [ "chrono", "serde" ], base_pass_count: 378, median_runtime_s: 23.4)
      create(:setup_recipe, ecosystem: "npm", consumer_repo: "webpack/postcss-loader",
        upstream_packages: [ "postcss" ], base_pass_count: 9, median_runtime_s: 17.1)

      get api_setup_recipes_path(ecosystem: "rust", package: "chrono")
      assert_response :success

      body = response.parsed_body
      assert_equal SetupRecipe::SCHEMA_VERSION, body["schema_version"]
      assert_equal 1, body["recipes"].size
      assert_equal "1Password/typeshare", body["recipes"].sole["consumer_repo"]
      assert_equal [ "chrono", "serde" ], body["recipes"].sole["upstream_packages"]
    end

    test "index rejects unsupported ecosystem with unprocessable_content" do
      get api_setup_recipes_path(ecosystem: "cobol")
      assert_response :unprocessable_content
    end

    test "show returns canonical JSON for one recipe and 404 when missing" do
      recipe = create(:setup_recipe, ecosystem: "ruby", consumer_repo: "spandx/spandx", upstream_packages: [ "public_suffix" ])

      get api_setup_recipe_path(recipe)
      assert_response :success
      assert_equal "spandx/spandx", response.parsed_body["consumer_repo"]
      assert_equal [ "public_suffix" ], response.parsed_body["upstream_packages"]

      get api_setup_recipe_path(SecureRandom.uuid)
      assert_response :not_found
    end
  end
end
