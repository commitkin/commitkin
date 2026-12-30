class SetupRecipe < ApplicationRecord
  class InvalidBundle < StandardError; end

  SCHEMA_VERSION = "commitkin.setup_recipe.v1"
  ECOSYSTEMS = %w[npm python go rust ruby].freeze
  ADMITTED_VIA = %w[deterministic quarantine ai_turn_1 ai_turn_2 ai_turn_3 manual].freeze
  SWAP_STRATEGIES = %w[
    node_modules_mount
    pythonpath_sitecustomize
    gowork_replace
    cargo_config_patch
    rubylib_prepend
  ].freeze
  MAX_BUNDLE_RECIPES = 500
  MAX_COMMAND_LENGTH = 512
  MAX_IMAGE_LENGTH = 255
  MAX_ENV_VALUE_LENGTH = 1024

  REPO_FORMAT = %r{\A[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+\z}
  SHA_FORMAT = /\A[0-9a-f]{40}\z/
  SHA256_FORMAT = /\A[0-9a-f]{64}\z/
  IMAGE_FORMAT = %r{\A[a-z0-9][a-z0-9._/-]*(?::[A-Za-z0-9_][A-Za-z0-9._-]{0,127})?(?:@sha256:[0-9a-f]{64})?\z}
  APT_PACKAGE_FORMAT = /\A[a-z0-9][a-z0-9+.-]{0,127}\z/
  ENV_KEY_FORMAT = /\A[A-Za-z_][A-Za-z0-9_]{0,127}\z/
  PACKAGE_FORMAT = /\A[^\s\x00-\x1f\x7f]{1,255}\z/
  CONTROL_CHARS = /[\x00-\x1f\x7f]/

  has_many :dependencies, class_name: "SetupRecipeDependency", dependent: :destroy, inverse_of: :setup_recipe

  scope :verified, -> { where.not(verified_at: nil).where("base_pass_count > 0") }
  scope :for_ecosystem, ->(ecosystem) { where(ecosystem: normalize_ecosystem(ecosystem)) }
  scope :for_consumer_repo, ->(repo) {
    where("lower(setup_recipes.consumer_repo) = ?", repo.to_s.strip.downcase).order(verified_at: :desc)
  }
  scope :for_upstream, ->(ecosystem, package) {
    normalized_ecosystem = normalize_ecosystem(ecosystem)
    normalized_package = package.to_s.strip
    where(id: SetupRecipeDependency.where(ecosystem: normalized_ecosystem, upstream_package: normalized_package).select(:setup_recipe_id))
      .order(verified_at: :desc, consumer_repo: :asc)
  }
  scope :recent_first, -> { order(verified_at: :desc, consumer_repo: :asc) }

  before_validation :normalize_fields

  validates :schema_version, inclusion: { in: [ SCHEMA_VERSION ] }
  validates :ecosystem, inclusion: { in: ECOSYSTEMS }
  validates :consumer_repo, presence: true, format: { with: REPO_FORMAT }
  validates :pinned_sha, presence: true, format: { with: SHA_FORMAT },
    uniqueness: { scope: [ :ecosystem, :consumer_repo ] }
  validates :base_image, presence: true, length: { maximum: MAX_IMAGE_LENGTH }, format: { with: IMAGE_FORMAT }
  validates :test_cmd, presence: true, length: { maximum: MAX_COMMAND_LENGTH }
  validates :immutability_sha256, presence: true, format: { with: SHA256_FORMAT }
  validates :admitted_via, inclusion: { in: ADMITTED_VIA }
  validates :base_pass_count, numericality: { only_integer: true, greater_than: 0 }
  validates :median_runtime_s, numericality: { greater_than_or_equal_to: 0 }
  validates :verified_at, presence: true

  validate :validate_consumer_repo_segments
  validate :validate_safe_base_image
  validate :validate_apt_packages
  validate :validate_env_map
  validate :validate_setup_cmds
  validate :validate_test_cmd_safety
  validate :validate_green_tests
  validate :validate_swap_hooks
  validate :validate_finite_runtime

  def self.normalize_ecosystem(value)
    normalized = value.to_s.strip.downcase
    normalized == "rubygems" ? "ruby" : normalized
  end

  def self.filter_verified(ecosystem: nil, package: nil)
    scope = verified.preload(:dependencies)
    normalized_package = package.to_s.strip.presence
    if ecosystem.present?
      normalized = normalize_ecosystem(ecosystem)
      normalized_package ? scope.for_upstream(normalized, normalized_package) : scope.for_ecosystem(normalized).recent_first
    elsif normalized_package
      scope.where(id: SetupRecipeDependency.where(upstream_package: normalized_package).select(:setup_recipe_id)).recent_first
    else
      scope.recent_first
    end
  end

  # Batch lookup returning the latest verified recipe keyed by lowercased consumer_repo.
  def self.latest_by_consumer_repo(ecosystem, consumer_repos)
    repos = consumer_repos.filter_map { it.to_s.strip.downcase.presence }.uniq
    return {} if repos.empty?

    verified
      .for_ecosystem(ecosystem)
      .where("lower(consumer_repo) IN (?)", repos)
      .includes(:dependencies)
      .order(verified_at: :desc)
      .each_with_object({}) do |recipe, indexed|
        key = recipe.consumer_repo.downcase
        indexed[key] ||= recipe
      end
  end

  def self.export_bundle(scope = verified.includes(:dependencies).order(:ecosystem, :consumer_repo, verified_at: :desc))
    {
      "schema_version" => SCHEMA_VERSION,
      "exported_at" => Time.current.utc.iso8601,
      "recipes" => scope.map(&:to_recipe_hash)
    }
  end

  def self.import_bundle!(payload)
    parsed = parse_bundle_payload(payload)
    raw_entries = extract_bundle_entries(parsed)
    raise InvalidBundle, "Bundle exceeds maximum of #{MAX_BUNDLE_RECIPES} recipes" if raw_entries.size > MAX_BUNDLE_RECIPES

    imported = []
    created_count = 0
    updated_count = 0

    transaction do
      raw_entries.each_with_index do |entry, index|
        recipe, created = upsert_recipe_entry!(entry, index:)
        imported << recipe
        if created
          created_count += 1
        else
          updated_count += 1
        end
      end
    end

    {
      schema_version: SCHEMA_VERSION,
      created_count:,
      updated_count:,
      recipes: imported.uniq(&:id)
    }
  end

  def upstream_packages
    dependencies.map(&:upstream_package).uniq.sort
  end

  def other_upstream_packages(excluding:)
    excluded = excluding.to_s.strip
    upstream_packages.reject { it == excluded }
  end

  def swap_strategy
    swap_hooks["strategy"]
  end

  def swap_proof_path
    swap_hooks["proof_path"]
  end

  def github_url
    "https://github.com/#{consumer_repo}"
  end

  def pinned_commit_url
    "https://github.com/#{consumer_repo}/tree/#{pinned_sha}"
  end

  def to_recipe_hash
    {
      "schema_version" => schema_version,
      "ecosystem" => ecosystem,
      "consumer_repo" => consumer_repo,
      "pinned_sha" => pinned_sha,
      "upstream_packages" => upstream_packages,
      "base_image" => base_image,
      "apt_packages" => apt_packages,
      "env" => env.sort.to_h,
      "setup_cmds" => setup_cmds,
      "test_cmd" => test_cmd,
      "green_tests" => green_tests,
      "swap_hooks" => swap_hooks.sort.to_h,
      "immutability_sha256" => immutability_sha256,
      "admitted_via" => admitted_via,
      "base_pass_count" => base_pass_count,
      "median_runtime_s" => median_runtime_s,
      "verified_at" => verified_at.utc.iso8601
    }
  end

  private_class_method def self.parse_bundle_payload(payload)
    case payload
    when String
      JSON.parse(payload)
    when Hash
      payload.deep_stringify_keys
    when ActionController::Parameters
      payload.to_unsafe_h.deep_stringify_keys
    else
      raise InvalidBundle, "Expected a JSON object for setup recipe bundle"
    end
  rescue JSON::ParserError => e
    raise InvalidBundle, "Invalid JSON payload: #{e.message}"
  end

  private_class_method def self.extract_bundle_entries(parsed)
    raise InvalidBundle, "Bundle root must be a JSON object" unless parsed.is_a?(Hash)

    if parsed["schema_version"] != SCHEMA_VERSION
      raise InvalidBundle, "Unsupported schema_version: expected #{SCHEMA_VERSION}"
    end

    if parsed.key?("recipes")
      entries = parsed["recipes"]
      raise InvalidBundle, "Bundle recipes must be an array" unless entries.is_a?(Array)
      raise InvalidBundle, "Bundle must contain at least one recipe" if entries.empty?

      entries
    else
      [ parsed ]
    end
  end

  private_class_method def self.upsert_recipe_entry!(entry, index:)
    raise InvalidBundle, "Recipe at index #{index} must be a JSON object" unless entry.is_a?(Hash)

    schema = entry["schema_version"].presence || SCHEMA_VERSION
    raise InvalidBundle, "Recipe at index #{index} has unsupported schema_version" unless schema == SCHEMA_VERSION

    upstream_packages = parse_upstream_packages(entry["upstream_packages"], index:)
    ecosystem = normalize_ecosystem(entry["ecosystem"])
    consumer_repo = entry["consumer_repo"].to_s.strip
    pinned_sha = entry["pinned_sha"].to_s.strip.downcase
    verified_at = parse_verified_at(entry["verified_at"], index:)

    recipe = find_or_initialize_by(ecosystem:, consumer_repo:, pinned_sha:)
    created = recipe.new_record?

    recipe.assign_attributes(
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
      verified_at: verified_at
    )
    recipe.save!

    existing = recipe.dependencies.pluck(:upstream_package).to_set
    upstream_packages.each do |package|
      next if existing.include?(package)

      recipe.dependencies.create!(ecosystem: recipe.ecosystem, upstream_package: package)
      existing << package
    end
    recipe.dependencies.reload

    [ recipe, created ]
  end

  private_class_method def self.parse_upstream_packages(raw, index:)
    unless raw.is_a?(Array) && raw.any?
      raise InvalidBundle, "Recipe at index #{index} must declare at least one upstream package"
    end

    packages = raw.map do |item|
      unless item.is_a?(String) && PACKAGE_FORMAT.match?(item.strip)
        raise InvalidBundle, "Recipe at index #{index} contains an invalid upstream package name"
      end

      item.strip
    end.uniq.sort

    raise InvalidBundle, "Recipe at index #{index} must declare at least one upstream package" if packages.empty?

    packages
  end

  private_class_method def self.parse_verified_at(raw, index:)
    case raw
    when Time, ActiveSupport::TimeWithZone
      raw
    when String
      raise InvalidBundle, "Recipe at index #{index} is missing verified_at" if raw.strip.empty?

      Time.iso8601(raw.strip)
    else
      raise InvalidBundle, "Recipe at index #{index} has invalid verified_at"
    end
  rescue ArgumentError
    raise InvalidBundle, "Recipe at index #{index} has invalid ISO-8601 verified_at"
  end

  private

  def normalize_fields
    self.schema_version = schema_version.to_s.strip.presence || SCHEMA_VERSION
    self.ecosystem = self.class.normalize_ecosystem(ecosystem) if ecosystem.present?
    self.consumer_repo = consumer_repo.to_s.strip if consumer_repo.present?
    self.pinned_sha = pinned_sha.to_s.strip.downcase if pinned_sha.present?
    self.base_image = base_image.to_s.strip if base_image.present?
    self.immutability_sha256 = immutability_sha256.to_s.strip.downcase if immutability_sha256.present?
    self.admitted_via = admitted_via.to_s.strip if admitted_via.present?
    self.test_cmd = test_cmd.to_s.strip if test_cmd.is_a?(String)
  end

  def validate_consumer_repo_segments
    return if consumer_repo.blank?

    owner, repo = consumer_repo.split("/", 2)
    return if owner.present? && repo.present? && !%w[. ..].include?(owner) && !%w[. ..].include?(repo)

    errors.add(:consumer_repo, :invalid)
  end

  def validate_safe_base_image
    return if base_image.blank?

    if base_image.include?("..") || base_image.include?("//") || CONTROL_CHARS.match?(base_image)
      errors.add(:base_image, :invalid)
    end
  end

  def validate_apt_packages
    unless apt_packages.is_a?(Array) && apt_packages.all? { it.is_a?(String) && APT_PACKAGE_FORMAT.match?(it) }
      errors.add(:apt_packages, :invalid)
    end
  end

  def validate_env_map
    unless env.is_a?(Hash) && env.all? { |k, v|
      k.is_a?(String) && ENV_KEY_FORMAT.match?(k) &&
        v.is_a?(String) && v.length <= MAX_ENV_VALUE_LENGTH && !CONTROL_CHARS.match?(v)
    }
      errors.add(:env, :invalid)
    end
  end

  def validate_setup_cmds
    unless setup_cmds.is_a?(Array) && setup_cmds.all? { |cmd|
      cmd.is_a?(String) && cmd.strip.present? && cmd.length <= MAX_COMMAND_LENGTH && !CONTROL_CHARS.match?(cmd)
    }
      errors.add(:setup_cmds, :invalid)
    end
  end

  def validate_test_cmd_safety
    return if test_cmd.blank?

    errors.add(:test_cmd, :invalid) if CONTROL_CHARS.match?(test_cmd)
  end

  def validate_green_tests
    unless green_tests.is_a?(Array) && green_tests.any? && green_tests.all? { |target|
      target.is_a?(String) && target.strip.present? && target.length <= MAX_COMMAND_LENGTH && !CONTROL_CHARS.match?(target)
    }
      errors.add(:green_tests, :invalid)
    end
  end

  def validate_swap_hooks
    unless swap_hooks.is_a?(Hash) && SWAP_STRATEGIES.include?(swap_hooks["strategy"])
      errors.add(:swap_hooks, :invalid)
      return
    end

    valid_entries = swap_hooks.all? do |key, value|
      key.is_a?(String) && ENV_KEY_FORMAT.match?(key) &&
        value.is_a?(String) && value.length <= MAX_COMMAND_LENGTH && !CONTROL_CHARS.match?(value)
    end
    errors.add(:swap_hooks, :invalid) unless valid_entries
  end

  def validate_finite_runtime
    return if median_runtime_s.nil?

    errors.add(:median_runtime_s, :invalid) unless median_runtime_s.is_a?(Numeric) && median_runtime_s.finite?
  end
end

# == Schema Information
#
# Table name: setup_recipes
# Database name: primary
#
#  id                  :uuid             not null, primary key
#  admitted_via        :string           not null
#  apt_packages        :jsonb            not null
#  base_image          :string           not null
#  base_pass_count     :integer          not null
#  consumer_repo       :string           not null
#  ecosystem           :string           not null
#  env                 :jsonb            not null
#  green_tests         :jsonb            not null
#  immutability_sha256 :string           not null
#  median_runtime_s    :float            not null
#  pinned_sha          :string           not null
#  schema_version      :string           default("commitkin.setup_recipe.v1"), not null
#  setup_cmds          :jsonb            not null
#  swap_hooks          :jsonb            not null
#  test_cmd            :string           not null
#  verified_at         :datetime         not null
#  created_at          :datetime         not null
#  updated_at          :datetime         not null
#
# Indexes
#
#  index_setup_recipes_on_ecosystem_and_verified_at         (ecosystem,verified_at)
#  index_setup_recipes_on_ecosystem_lower_repo_verified_at  (ecosystem, lower((consumer_repo)::text), verified_at DESC)
#  index_setup_recipes_on_ecosystem_repo_and_sha            (ecosystem,consumer_repo,pinned_sha) UNIQUE
#
