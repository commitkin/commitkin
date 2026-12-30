require "time"

class SetupRecipe::BundleImport
  def initialize(payload)
    @payload = payload
  end

  def import!
    raw_entries = extract_entries(parse_payload)
    if raw_entries.size > SetupRecipe::MAX_BUNDLE_RECIPES
      raise SetupRecipe::InvalidBundle, "Bundle exceeds maximum of #{SetupRecipe::MAX_BUNDLE_RECIPES} recipes"
    end

    imported = []
    created_count = 0
    updated_count = 0

    SetupRecipe.transaction do
      raw_entries.each_with_index do |entry, index|
        recipe, created = upsert_entry!(entry, index:)
        imported << recipe
        if created
          created_count += 1
        else
          updated_count += 1
        end
      end
    end

    {
      schema_version: SetupRecipe::SCHEMA_VERSION,
      created_count:,
      updated_count:,
      recipes: imported.uniq(&:id)
    }
  end

  private

  def parse_payload
    case @payload
    when String
      JSON.parse(@payload)
    when Hash
      @payload.deep_stringify_keys
    else
      raise SetupRecipe::InvalidBundle, "Expected a JSON object for setup recipe bundle"
    end
  rescue JSON::ParserError => e
    raise SetupRecipe::InvalidBundle, "Invalid JSON payload: #{e.message}"
  end

  def extract_entries(parsed)
    raise SetupRecipe::InvalidBundle, "Bundle root must be a JSON object" unless parsed.is_a?(Hash)

    if parsed["schema_version"] != SetupRecipe::SCHEMA_VERSION
      raise SetupRecipe::InvalidBundle, "Unsupported schema_version: expected #{SetupRecipe::SCHEMA_VERSION}"
    end

    if parsed.key?("recipes")
      entries = parsed["recipes"]
      raise SetupRecipe::InvalidBundle, "Bundle recipes must be an array" unless entries.is_a?(Array)
      raise SetupRecipe::InvalidBundle, "Bundle must contain at least one recipe" if entries.empty?

      entries
    else
      [ parsed ]
    end
  end

  def upsert_entry!(entry, index:)
    raise SetupRecipe::InvalidBundle, "Recipe at index #{index} must be a JSON object" unless entry.is_a?(Hash)

    schema = entry["schema_version"].presence || SetupRecipe::SCHEMA_VERSION
    unless schema == SetupRecipe::SCHEMA_VERSION
      raise SetupRecipe::InvalidBundle, "Recipe at index #{index} has unsupported schema_version"
    end

    upstream_packages = parse_upstream_packages(entry["upstream_packages"], index:)
    ecosystem = SetupRecipe.normalize_ecosystem(entry["ecosystem"])
    consumer_repo = entry["consumer_repo"].to_s.strip
    pinned_sha = entry["pinned_sha"].to_s.strip.downcase
    verified_at = parse_verified_at(entry["verified_at"], index:)

    attributes = {
      schema_version: schema,
      base_image: entry["base_image"],
      apt_packages: entry.fetch("apt_packages", []),
      env: entry.fetch("env", {}),
      setup_cmds: entry.fetch("setup_cmds", []),
      test_cmd: entry["test_cmd"],
      green_tests: entry.fetch("green_tests", []),
      swap_hooks: entry.fetch("swap_hooks", {}),
      immutability_sha256: entry["immutability_sha256"],
      admitted_via: entry["admitted_via"],
      base_pass_count: entry["base_pass_count"],
      median_runtime_s: entry["median_runtime_s"],
      verified_at:
    }

    recipe, created = upsert_recipe_record!(ecosystem:, consumer_repo:, pinned_sha:, attributes:)

    existing = recipe.dependencies.pluck(:upstream_package).to_set
    upstream_packages.each do |package|
      next if existing.include?(package)

      recipe.dependencies.create!(ecosystem: recipe.ecosystem, upstream_package: package)
      existing << package
    end
    recipe.dependencies.reload

    [ recipe, created ]
  end

  def upsert_recipe_record!(ecosystem:, consumer_repo:, pinned_sha:, attributes:)
    if (recipe = find_locked_recipe(ecosystem:, consumer_repo:, pinned_sha:))
      recipe.update!(attributes)
      return [ recipe, false ]
    end

    recipe = SetupRecipe.new(ecosystem:, consumer_repo:, pinned_sha:, **attributes)
    SetupRecipe.transaction(requires_new: true) { recipe.save! }
    [ recipe, true ]
  rescue ActiveRecord::RecordNotUnique
    recipe = find_locked_recipe(ecosystem:, consumer_repo:, pinned_sha:)
    raise unless recipe

    recipe.update!(attributes)
    [ recipe, false ]
  end

  def find_locked_recipe(ecosystem:, consumer_repo:, pinned_sha:)
    SetupRecipe.lock.where(ecosystem:, pinned_sha:)
      .where("lower(consumer_repo) = ?", consumer_repo.downcase).first
  end

  def parse_upstream_packages(raw, index:)
    unless raw.is_a?(Array) && raw.any?
      raise SetupRecipe::InvalidBundle, "Recipe at index #{index} must declare at least one upstream package"
    end

    packages = raw.map do |item|
      unless item.is_a?(String) && SetupRecipe::PACKAGE_FORMAT.match?(item.strip)
        raise SetupRecipe::InvalidBundle, "Recipe at index #{index} contains an invalid upstream package name"
      end

      item.strip
    end.uniq.sort

    raise SetupRecipe::InvalidBundle, "Recipe at index #{index} must declare at least one upstream package" if packages.empty?

    packages
  end

  def parse_verified_at(raw, index:)
    case raw
    when Time, ActiveSupport::TimeWithZone
      raw
    when String
      raise SetupRecipe::InvalidBundle, "Recipe at index #{index} is missing verified_at" if raw.strip.empty?

      Time.iso8601(raw.strip)
    else
      raise SetupRecipe::InvalidBundle, "Recipe at index #{index} has invalid verified_at"
    end
  rescue ArgumentError
    raise SetupRecipe::InvalidBundle, "Recipe at index #{index} has invalid ISO-8601 verified_at"
  end
end
