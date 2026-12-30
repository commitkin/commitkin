require "test_helper"

class SetupRecipeTest < ActiveSupport::TestCase
  test "validates portable commitkin.setup_recipe.v1 fields and rejects unsafe inputs" do
    recipe = build(:setup_recipe)
    assert recipe.valid?, recipe.errors.full_messages.to_sentence

    unsafe_cases = {
      schema_version: "commitkin.setup_recipe.v0",
      ecosystem: "elixir",
      consumer_repo: "../etc/passwd",
      pinned_sha: "abc1234",
      base_image: "golang:1.27; rm -rf /",
      apt_packages: [ "curl && id" ],
      env: { "BAD-KEY" => "1" },
      setup_cmds: [ "go mod download\nid" ],
      test_cmd: "go test\nwhoami",
      green_tests: [],
      swap_hooks: { "strategy" => "arbitrary_exec" },
      immutability_sha256: "not-hex",
      admitted_via: "unknown",
      base_pass_count: 0,
      median_runtime_s: -1.0
    }

    unsafe_cases.each do |attr, bad_value|
      candidate = build(:setup_recipe, attr => bad_value)
      assert_not candidate.valid?, "expected #{attr}=#{bad_value.inspect} to be invalid"
    end

    infinite_runtime = build(:setup_recipe, median_runtime_s: Float::INFINITY)
    assert_not infinite_runtime.valid?
    assert_includes infinite_runtime.errors[:median_runtime_s], I18n.t("errors.messages.invalid")
  end

  test "dependency rejects ecosystem mismatch with its parent recipe" do
    recipe = create(:setup_recipe, ecosystem: "go")
    dependency = recipe.dependencies.build(ecosystem: "rust", upstream_package: "chrono")

    assert_not dependency.valid?
    assert_includes dependency.errors[:ecosystem], I18n.t("errors.messages.invalid")
  end

  test "for_upstream indexes multi-upstream inheritance and normalizes rubygems to ruby" do
    ruby_recipe = create(:setup_recipe,
      ecosystem: "ruby",
      consumer_repo: "spandx/spandx",
      upstream_packages: [ "public_suffix", "thor" ])
    create(:setup_recipe,
      ecosystem: "go",
      consumer_repo: "homeport/dyff",
      upstream_packages: [ "github.com/spf13/pflag" ])

    matches = SetupRecipe.for_upstream("rubygems", "public_suffix").preload(:dependencies).to_a
    assert_equal [ ruby_recipe ], matches
    assert_equal [ "public_suffix", "thor" ], matches.sole.upstream_packages
    assert_equal [ ruby_recipe ], SetupRecipe.for_upstream("ruby", "thor").to_a
    assert_empty SetupRecipe.for_upstream("ruby", "nokogiri")
  end

  test "import_bundle! atomically upserts recipes and merges upstream packages across imports" do
    sha = "a" * 40
    digest = "b" * 64
    bundle_one = {
      "schema_version" => SetupRecipe::SCHEMA_VERSION,
      "recipes" => [
        {
          "schema_version" => SetupRecipe::SCHEMA_VERSION,
          "ecosystem" => "go",
          "consumer_repo" => "homeport/dyff",
          "pinned_sha" => sha,
          "upstream_packages" => [ "github.com/spf13/pflag" ],
          "base_image" => "ck-setup-base-go:v1",
          "apt_packages" => [ "tzdata" ],
          "env" => { "GOTOOLCHAIN" => "local" },
          "setup_cmds" => [ "go mod download" ],
          "test_cmd" => "go test",
          "green_tests" => [ "./pkg/dyff" ],
          "swap_hooks" => { "strategy" => "gowork_replace", "proof_path" => "/upstream" },
          "immutability_sha256" => digest,
          "admitted_via" => "deterministic",
          "base_pass_count" => 2,
          "median_runtime_s" => 17.4,
          "verified_at" => "2026-12-30T01:24:42Z"
        }
      ]
    }

    first = SetupRecipe.import_bundle!(bundle_one)
    assert_equal 1, first[:created_count]
    assert_equal 0, first[:updated_count]

    bundle_two = bundle_one.deep_dup
    bundle_two["recipes"][0]["consumer_repo"] = "Homeport/Dyff"
    bundle_two["recipes"][0]["upstream_packages"] = [ "github.com/spf13/cobra" ]
    bundle_two["recipes"][0]["base_pass_count"] = 6

    second = SetupRecipe.import_bundle!(bundle_two)
    assert_equal 0, second[:created_count]
    assert_equal 1, second[:updated_count]
    assert_equal 1, SetupRecipe.where(ecosystem: "go", pinned_sha: sha).count

    recipe = SetupRecipe.find_by!(ecosystem: "go", consumer_repo: "homeport/dyff", pinned_sha: sha)
    assert_equal [ "github.com/spf13/cobra", "github.com/spf13/pflag" ], recipe.upstream_packages
    assert_equal 6, recipe.base_pass_count

    duplicate = build(:setup_recipe, ecosystem: "go", consumer_repo: "HOMEPORT/DYFF", pinned_sha: sha)
    assert_not duplicate.valid?
    assert_includes duplicate.errors[:consumer_repo], I18n.t("errors.messages.taken")

    exported = SetupRecipe.export_bundle(SetupRecipe.where(id: recipe.id))
    assert_equal SetupRecipe::SCHEMA_VERSION, exported["schema_version"]
    assert_equal [ "github.com/spf13/cobra", "github.com/spf13/pflag" ], exported["recipes"].sole["upstream_packages"]
  end

  test "import_bundle! rolls back completely when any recipe in the bundle is invalid" do
    valid_entry = build(:setup_recipe, ecosystem: "rust", consumer_repo: "1Password/typeshare").to_recipe_hash
      .merge("upstream_packages" => [ "chrono" ])
    invalid_entry = valid_entry.merge("consumer_repo" => "bad/repo", "base_image" => "rust:1; whoami")

    assert_no_difference [ "SetupRecipe.count", "SetupRecipeDependency.count" ] do
      assert_raises(ActiveRecord::RecordInvalid) do
        SetupRecipe.import_bundle!({
          "schema_version" => SetupRecipe::SCHEMA_VERSION,
          "recipes" => [ valid_entry, invalid_entry ]
        })
      end
    end
  end

  test "latest_by_consumer_repo matches case-insensitively and returns the latest verified recipe" do
    older = create(:setup_recipe, ecosystem: "npm", consumer_repo: "webpack/postcss-loader",
      verified_at: 2.days.ago, upstream_packages: [ "postcss" ])
    newer = create(:setup_recipe, ecosystem: "npm", consumer_repo: "webpack/postcss-loader",
      verified_at: 1.hour.ago, upstream_packages: [ "postcss" ])

    indexed = SetupRecipe.latest_by_consumer_repo("npm", [ "Webpack/PostCSS-Loader" ])
    assert_equal newer, indexed["webpack/postcss-loader"]
    assert_not_equal older, indexed["webpack/postcss-loader"]
  end

  test "import_bundle! accepts a single recipe object and rejects malformed JSON" do
    single_recipe = build(:setup_recipe, ecosystem: "npm", consumer_repo: "webpack/postcss-loader")
      .to_recipe_hash.merge("upstream_packages" => [ "postcss" ])

    result = SetupRecipe.import_bundle!(single_recipe.to_json)
    assert_equal 1, result[:created_count]
    assert_equal [ "postcss" ], result[:recipes].sole.upstream_packages

    assert_raises(SetupRecipe::InvalidBundle) { SetupRecipe.import_bundle!("{not json") }
  end

  test "import_bundle! recovers from concurrent creation and merges upstream packages" do
    existing = create(:setup_recipe, ecosystem: "go", consumer_repo: "homeport/dyff",
      upstream_packages: [ "github.com/spf13/pflag" ])
    payload = {
      "schema_version" => SetupRecipe::SCHEMA_VERSION,
      "recipes" => [
        existing.to_recipe_hash.merge(
          "upstream_packages" => [ "github.com/spf13/cobra" ],
          "base_pass_count" => 99
        )
      ]
    }

    lock_calls = 0
    real_lock = SetupRecipe.method(:lock)
    racing_record = SetupRecipe.new

    SetupRecipe.stub(:lock, ->(*args) { (lock_calls += 1) == 1 ? SetupRecipe.none : real_lock.call(*args) }) do
      racing_record.stub(:valid?, true) do
        SetupRecipe.stub(:new, ->(**attrs) { racing_record.assign_attributes(attrs); racing_record }) do
          result = SetupRecipe.import_bundle!(payload)
          assert_equal 0, result[:created_count]
          assert_equal 1, result[:updated_count]
          assert_equal [ "github.com/spf13/cobra", "github.com/spf13/pflag" ], result[:recipes].sole.upstream_packages
        end
      end
    end

    assert_equal 99, existing.reload.base_pass_count
    assert_equal [ "github.com/spf13/cobra", "github.com/spf13/pflag" ], existing.upstream_packages
  end

  test "accepts micro_slice admission stage through validations, database constraint, and bundle import" do
    payload = {
      "schema_version" => SetupRecipe::SCHEMA_VERSION,
      "recipes" => [
        build(:setup_recipe,
          ecosystem: "go",
          consumer_repo: "go-dev-frame/sponge",
          admitted_via: "micro_slice",
          green_tests: [ "pkg/goredis/goredis_test.go" ]).to_recipe_hash
          .merge("upstream_packages" => [ "github.com/redis/go-redis/v9" ])
      ]
    }

    result = SetupRecipe.import_bundle!(payload)
    recipe = result[:recipes].sole
    assert_equal 1, result[:created_count]
    assert_equal "micro_slice", recipe.reload.admitted_via
    assert_equal [ "pkg/goredis/goredis_test.go" ], recipe.green_tests

    assert_raises(ActiveRecord::StatementInvalid) do
      recipe.update_column(:admitted_via, "invalid_stage")
    end
  end
end
