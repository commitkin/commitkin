require "pathname"
require "shellwords"

class Library < ApplicationRecord
  self.inheritance_column = :ecosystem
  ECOSYSTEMS = %w[npm python php go rust rubygems].freeze
  # Manifests come from customer repositories, so one that doesn't have its tool's shape is rejected.
  MALFORMED_MANIFEST = [ JSON::ParserError, TomlRB::Error, GoManifest::Invalid, Octokit::NotFound, TypeError, NoMethodError ].freeze
  WORKSPACE_GLOB = File::FNM_PATHNAME | File::FNM_EXTGLOB

  belongs_to :repository
  has_one :pending_first_check_count
  has_many :consumers, dependent: :destroy
  has_many :comparisons, dependent: :destroy
  has_many :public_consumer_suggestions, dependent: :destroy
  has_many :ecosystem_suites, dependent: :destroy
  has_many :ecosystem_schedules, dependent: :destroy
  has_many :notification_channels, dependent: :destroy
  broadcasts_refreshes
  validates :repository_id, uniqueness: true
  validates :ecosystem, inclusion: { in: ECOSYSTEMS }

  def self.sti_name = name.demodulize.underscore

  # Every ecosystem shares Library's routes, form parameters and translations.
  def self.model_name
    @model_name ||= ActiveModel::Name.new(Library)
  end

  # An unknown ecosystem from the form builds a plain Library, which the inclusion validation rejects.
  def self.sti_class_for(type_name)
    ECOSYSTEMS.include?(type_name) ? "Library::#{type_name.camelize}".constantize : self
  end

  # Where a manifest may sit: any directory below the repository root, without . or .. segments.
  def self.manifest_pattern(filename)
    %r{\A(?:(?!\.{1,2}/)[\w.-]+/)*#{Regexp.escape(filename)}\z}
  end

  def self.lockfile_path
    @lockfile_path ||= %r{\A(?:[\w.-]+/)*#{Regexp.union(ECOSYSTEMS.flat_map { sti_class_for(it)::LOCKFILES.keys })}\z}
  end

  # Verified and discovered consumer counts for each library, in one query.
  def self.coverage(libraries)
    return {} if libraries.empty?

    Consumer.where(library: libraries).group(:library_id)
      .pluck(:library_id, Arel.sql("COUNT(*) FILTER (WHERE consumers.state = 'enabled')"), Arel.sql("COUNT(*)"))
      .to_h { |id, verified, found| [ id, { verified:, found: } ] }
  end

  # Ecosystems that read the package name from the manifest override this; the base just saves.
  def register
    save
  end

  class InvalidEcosystemRun < StandardError; end

  def trigger_ecosystem_run!(trigger: :manual, ref: nil, number: nil, base_sha: nil, head_sha: nil, mode: "single", suite_names: nil, schedule: nil, triggered_by_login: nil, trigger_comment_id: nil)
    raise InvalidEcosystemRun unless EcosystemSchedule::MODES.include?(mode)
    raise InvalidEcosystemRun if trigger.to_s == "comment" && trigger_comment_id.blank?

    with_lock do
      if trigger_comment_id
        existing = comparisons.trigger_comment.find_by(trigger_comment_id:)
        return existing if existing
      end

      suites = ecosystem_suites.enabled.ordered
      if suite_names.present?
        suites = suites.where(name: suite_names).to_a
        raise InvalidEcosystemRun if (suite_names - suites.map(&:name)).any?
      else
        suites = suites.reject { it.config["bulk"] == false }
      end
      raise InvalidEcosystemRun if suites.empty?

      ref = ref.presence || repository.default_branch
      raise InvalidEcosystemRun if ref.blank? && head_sha.blank?
      if head_sha.blank? || (mode == "differential" && base_sha.blank?)
        commit = repository.github_installation.with_rest_client { it.commit(repository.full_name, head_sha.presence || ref) }
        head_sha = commit.sha
        base_sha ||= commit.parents.first&.sha if mode == "differential"
      end
      base_sha ||= head_sha if mode == "single"
      raise InvalidEcosystemRun unless [ base_sha, head_sha ].all? { it.to_s.match?(/\A[0-9a-f]{40}\z/) }
      raise InvalidEcosystemRun if mode == "differential" && head_sha == base_sha

      comparison = comparisons.create!(
        number:, trigger:, ref:, mode:, base_sha:, head_sha:, merge_sha: head_sha,
        fork: false, status: :running, ecosystem_schedule: schedule, rolldown_ref: schedule&.rolldown_ref,
        triggered_by_login:, trigger_comment_id:
      )
      suites.each do |suite|
        command = suite.test_commands.join(" && ").presence || "test"
        if suite.config["adapter"]
          args = [ "commitkin", "ecosystem", "run", suite.name, "--config", ".commitkin/ecosystem/ecosystem.yml", "--mode", mode, "--commit", head_sha ]
          args.push("--base", base_sha) if mode == "differential"
          args.push("--rolldown-ref", comparison.rolldown_ref) if comparison.rolldown_ref
          command = Shellwords.join(args)
        end
        execution = comparison.executions.create!(
          kind: :comparison, ecosystem_suite: suite, configuration_key: suite.configuration_key,
          command:,
          locked_version: head_sha, base_sha:, candidate_sha: head_sha, execution_mode: mode, attempt: 1
        )
        DispatchJob.perform_later(execution)
      end
      PublishCheckJob.perform_later(comparison)
      comparison
    end
  rescue Octokit::NotFound, Octokit::UnprocessableEntity
    raise InvalidEcosystemRun
  end

  def count_first_check!
    AnalyticsCounter.measure do
      claimed = PendingFirstCheckCount.where(library: self).delete_all
      AnalyticsCounter.record!("first_package_check_completed") if claimed == 1
    end
  end

  def runner_package
    { ecosystem:, package: name, manifest: manifest_path }
  end

  # Lockfile names this ecosystem's apps commit, each with the Lockfile class that reads it.
  def lockfiles
    self.class::LOCKFILES
  end

  def lockfile_names
    lockfiles.keys
  end

  def reads_name_from_manifest?
    true
  end

  def frameworks
    []
  end

  # Go lists the minimum version each module requires rather than a locked one.
  def requires_minimum_version?
    false
  end

  # The runner reports the version the package manager selected for each side of a comparison.
  def selects_version_per_side?
    false
  end

  def reports_selected_version?
    requires_minimum_version? || selects_version_per_side?
  end

  # The runner workflow reads each ecosystem's settings as COMMITKIN_<ECOSYSTEM>_*.
  def workflow_variable(name)
    name.sub("COMMITKIN_", "COMMITKIN_#{ecosystem.upcase}_")
  end

  def native_ci_ecosystem
    SetupRecipe.supported_ecosystem(ecosystem)
  end

  def native_ci_supported?
    native_ci_ecosystem.present?
  end

  def native_ci_override_snippet(workdir: nil)
    target_ecosystem = native_ci_ecosystem
    return unless target_ecosystem

    lines = [
      "- uses: commitkin/commitkin/actions/override@master",
      "  with:",
      "    ecosystem: #{target_ecosystem}",
      "    package: #{yaml_inline_scalar(name)}",
      "    repo: #{yaml_inline_scalar(repository.full_name)}",
      "    ref: ${{ inputs.commitkin_ref }}"
    ]
    normalized_workdir = workdir.to_s.strip.presence
    lines << "    workdir: #{yaml_inline_scalar(normalized_workdir)}" if normalized_workdir && normalized_workdir != "."
    lines.join("\n")
  end

  def native_ci_workflow_dispatch_snippet
    return unless native_ci_supported?

    <<~YAML.chomp
      on:
        workflow_dispatch:
          inputs:
            commitkin_ref:
              description: Upstream ref or commit SHA to test
              required: true
    YAML
  end

  def native_ci_shadow_workflow_command(workdir: nil)
    target_ecosystem = native_ci_ecosystem
    return unless target_ecosystem

    parts = [
      "commitkin shadow-workflow",
      "--ecosystem #{target_ecosystem}",
      "--package #{Shellwords.escape(name)}"
    ]
    normalized_workdir = workdir.to_s.strip.presence
    parts << "--workdir #{Shellwords.escape(normalized_workdir)}" if normalized_workdir && normalized_workdir != "."
    parts << "--output .github/workflows/commitkin-shadow.yml"
    parts.join(" ")
  end

  # Whether each setup step is done: the App reaches another repository, a lockfile there uses
  # the package, and a consumer's test command has been verified.
  def setup_checklist
    { install: repository.github_installation.repositories.active.where.not(id: repository_id).exists?,
      discover: consumers.exists?, verify: consumers.enabled.exists? }
  end

  def discover
    repository.github_installation.repositories.active.find_each { |repo| DiscoveryJob.perform_later(repo) }
  end

  def public_discovery_supported?
    false
  end

  def refresh_public_consumers!(**)
    []
  end

  def lookup_symbol_gaps!(_symbols)
    []
  end

  # Enabled consumers whose authorization still holds; a fork PR runs only where the app allows forks.
  def eligible_consumers(fork:)
    authorized = consumers.enabled.authorized.includes(:repository, :enrollment).to_a
    fork ? authorized.select { it.enrollment&.allow_forks? } : authorized
  end

  def dispatch_order(eligible)
    eligible
  end

  def cli_discovery(repositories, consumer_name:, include_gaps:, fresh: false)
    result = { **runner_package, default_branch: repository.default_branch, consumers: [] }
    result[:gaps] = [] if include_gaps
    cli_consumers_visible_to(repositories, consumer_name:, include_gaps:, fresh:).each do |consumer|
      app = consumer.repository
      target = { repository: app.full_name, lockfile: consumer.lockfile }
      if consumer.enabled?
        result[:consumers] << { **target, default_branch: app.default_branch,
          command: consumer.command_arguments, framework: consumer.framework }.compact
      else
        result[:gaps] << { **target, reason: consumer.discovery_issue? ? "unsupported_dependency" : consumer.state }
      end
    end
    result
  end

  private

  def cli_consumers_visible_to(repositories, consumer_name:, include_gaps:, fresh:)
    authorized = consumers.authorized
    authorized = authorized.where(repository: Repository.with_full_name(consumer_name)) if consumer_name
    visible = authorized.where(repository: repositories)
    visible = visible.enabled unless include_gaps

    # Public enrollment shares verified commands only. Setup state requires access to the app.
    public_apps = authorized.enabled.where.not(enrollment_id: nil).where(repository: Repository.active.where(private: false))
    visible.or(public_apps)
      .preload(repository: { github_installation: :account }).order(:repository_id, :lockfile)
      .select { |consumer| !consumer.enrollment_id? || consumer.repository.github_visibility_matches?(fresh:) }
  end

  def reject_manifest(error)
    errors.add(:manifest_path, error)
    false
  end

  # A manifest of the wrong shape and a bug in its reader both raise these, so they're reported.
  def reject_malformed_manifest(error, exception)
    Rails.error.report(exception, handled: true, severity: :warning) if exception.is_a?(TypeError) || exception.is_a?(NoMethodError)
    reject_manifest(error)
  end

  def manifest_contents(api, path)
    file = api.contents(repository.full_name, path:, ref: repository.default_branch)
    GitHub::API.decode_text(file.content) if file.type == "file"
  end

  def read_manifest(api, path)
    contents = manifest_contents(api, path)
    parse_manifest(contents) if contents
  end

  def parse_manifest(contents)
    JSON.parse(contents)
  end

  # The block picks the package entry from the parsed manifest, or nil for a workspace root.
  # A member of a workspace declared in a parent directory is not registrable either.
  def registrable_manifest
    repository.github_installation.with_rest_client do |api|
      manifest = read_manifest(api, manifest_path)
      next unless manifest
      entry = yield manifest
      entry unless entry.nil? || workspace_member?(api)
    end
  end

  def workspace_member?(api)
    directory = Pathname.new(manifest_path).dirname
    return false if directory.to_s == "."
    (directory.ascend.drop(1) + [ Pathname.new(".") ]).any? do |ancestor|
      begin
        parent = read_manifest(api, ancestor.join(File.basename(manifest_path)).cleanpath.to_s)
      rescue Octokit::NotFound
        next false
      end
      parent && workspace_includes?(parent, directory.relative_path_from(ancestor).to_s)
    end
  end

  def workspace_includes?(_parent, _relative)
    false
  end

  # Workspace globs may start with ./ or end with /, which File.fnmatch? would match literally.
  def workspace_glob?(pattern, relative)
    File.fnmatch?(Pathname.new(pattern).cleanpath.to_s, relative, WORKSPACE_GLOB)
  end

  def yaml_inline_scalar(value)
    text = value.to_s
    return text if text.match?(/\A[A-Za-z0-9][A-Za-z0-9_.\/-]*\z/) && !%w[true false null yes no on off].include?(text.downcase)

    text.to_json
  end
end

# == Schema Information
#
# Table name: libraries
# Database name: primary
#
#  id                            :uuid             not null, primary key
#  ecosystem                     :string           not null
#  manifest_path                 :string           not null
#  name                          :string           not null
#  public_discovery_refreshed_at :datetime
#  created_at                    :datetime         not null
#  updated_at                    :datetime         not null
#  repository_id                 :uuid             not null
#
# Indexes
#
#  index_libraries_on_repository_id  (repository_id) UNIQUE
#
# Foreign Keys
#
#  fk_rails_...  (repository_id => repositories.id)
#
