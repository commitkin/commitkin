require "application_system_test_case"

class SetupRecipesTest < ApplicationSystemTestCase
  test "visitors can browse, filter, and inspect verified shared setup recipes" do
    go_recipe = create(:setup_recipe,
      ecosystem: "go",
      consumer_repo: "homeport/dyff",
      admitted_via: "micro_slice",
      upstream_packages: [ "github.com/spf13/pflag", "github.com/spf13/cobra" ])
    create(:setup_recipe,
      ecosystem: "npm",
      consumer_repo: "webpack/postcss-loader",
      upstream_packages: [ "postcss" ])

    visit setup_recipes_path
    assert_selector "main h1", text: I18n.t("setup_recipes.index.title")
    assert_link "homeport/dyff", href: setup_recipe_path(go_recipe)
    assert_selector ".badge--caution", text: I18n.t("setup_recipes.admission_stages.micro_slice")
    assert_link "webpack/postcss-loader"

    within(".filter-bar") { click_link "Go (1)" }
    assert_link "homeport/dyff"
    assert_no_link "webpack/postcss-loader"

    click_link "homeport/dyff"
    assert_current_path setup_recipe_path(go_recipe)
    assert_selector "main h1", text: "homeport/dyff"
    assert_selector ".badge--caution", text: I18n.t("setup_recipes.admission_stages.micro_slice")
    assert_text go_recipe.immutability_sha256
    assert_link "github.com/spf13/cobra"
    assert_link "github.com/spf13/pflag"
  end

  test "a package page surfaces inherited verified recipes and badges for matching consumers" do
    user = users(:one)
    producer = repositories(:one)
    library = create(:library, repository: producer, ecosystem: "go", name: "example.org/prices", manifest_path: "go.mod", public_discovery_refreshed_at: 5.minutes.ago)
    suggestion = create(:public_consumer_suggestion, library:, repository_full_name: "homeport/dyff")
    recipe = create(:setup_recipe,
      ecosystem: "go",
      consumer_repo: suggestion.repository_full_name,
      upstream_packages: [ "example.org/prices", "github.com/spf13/cobra" ])

    stub_github_access(user)
    stub_github_organization_membership(user, producer.owner)
    sign_in_via_github(user)

    visit library_path(library)
    assert_selector "#shared-setup-recipes", text: I18n.t("libraries.setup_recipes.heading")
    assert_selector ".badge--pass", text: I18n.t("setup_recipes.shared.verified_badge")
    assert_link "homeport/dyff", href: setup_recipe_path(recipe)
  end
end
