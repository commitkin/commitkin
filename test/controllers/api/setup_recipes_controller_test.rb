require "test_helper"

module API
  class SetupRecipesControllerTest < ActionDispatch::IntegrationTest
    test "index returns a portable commitkin.setup_recipe.v1 bundle filtered by ecosystem and package" do
      create(:setup_recipe, ecosystem: "rust", consumer_repo: "1Password/typeshare",
        upstream_packages: [ "chrono", "serde" ])
      create(:setup_recipe, ecosystem: "npm", consumer_repo: "webpack/postcss-loader",
        upstream_packages: [ "postcss" ])

      get api_setup_recipes_path(ecosystem: "rust", package: "chrono")
      assert_response :success

      body = response.parsed_body
      assert_equal SetupRecipe::SCHEMA_VERSION, body["schema_version"]
      assert_equal 1, body["recipes"].size
      assert_equal "1Password/typeshare", body["recipes"].sole["consumer_repo"]
      assert_equal [ "chrono", "serde" ], body["recipes"].sole["upstream_packages"]
    end

    test "index rejects unsupported ecosystem with unprocessable_content and malformed params with bad_request" do
      get api_setup_recipes_path(ecosystem: "cobol")
      assert_response :unprocessable_content

      get api_setup_recipes_path, params: { ecosystem: [ "rust" ] }
      assert_response :bad_request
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
