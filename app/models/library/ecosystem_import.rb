require "yaml"

class Library::EcosystemImport
  MAX_BYTES = 512.kilobytes

  class InvalidConfig < StandardError; end

  def initialize(library)
    @library = library
  end

  def import_yaml!(yaml_text)
    raise InvalidConfig, "Ecosystem configuration is empty" if yaml_text.blank?
    raise InvalidConfig, "Ecosystem configuration exceeds 512 KiB limit" if yaml_text.bytesize > MAX_BYTES

    parsed = YAML.safe_load(yaml_text, permitted_classes: [], permitted_symbols: [], aliases: false)
    raise InvalidConfig, "Configuration must be a YAML mapping" unless parsed.is_a?(Hash)
    raise InvalidConfig, "version must be 1" unless parsed["version"] == 1

    suites = parsed["suites"]
    raise InvalidConfig, "suites must be a non-empty mapping" unless suites.is_a?(Hash) && suites.any?

    defaults = parsed["defaults"].is_a?(Hash) ? parsed["defaults"] : {}
    adapter = parsed["adapter"].presence
    suites_dir = parsed["suites_dir"].presence || "tests"
    producer_repo = parsed.dig("producer", "repo").presence
    default_branch = parsed.dig("producer", "default_branch").presence || "main"

    raw_schedules =
      if parsed["schedules"].is_a?(Array)
        parsed["schedules"]
      elsif parsed["schedule"].is_a?(Hash)
        [ parsed["schedule"] ]
      else
        []
      end

    imported_suites = []
    imported_schedules = []

    ActiveRecord::Base.transaction do
      suites.each do |suite_name, spec|
        spec = {} if spec.nil?
        raise InvalidConfig, "suite #{suite_name} must be a mapping" unless spec.is_a?(Hash)

        repo_name = spec["repo"].presence || (adapter.present? ? producer_repo : nil)
        raise InvalidConfig, "suite #{suite_name} requires repo" if repo_name.blank?

        suite_config = spec.slice(
          "module", "bulk", "selectable", "workdir", "isolated_dir",
          "before_install", "before_build", "build", "before_test", "test",
          "overrides", "env", "expected_failure_reason", "notes"
        )
        if adapter.present?
          suite_config["adapter"] = adapter.to_s
          suite_config["builds_dir"] = parsed["builds_dir"].presence || "builds"
          suite_config["defaults"] = defaults
          suite_config.merge!(spec.slice("memory", "shm_size", "pids_limit", "cpus"))
          suite_config["module"] ||= "#{suites_dir}/#{suite_name}.ts"
        end

        record = @library.ecosystem_suites.find_or_initialize_by(name: suite_name.to_s)
        record.assign_attributes(
          repository_full_name: repo_name.to_s,
          branch: spec["branch"].presence || default_branch,
          runtime: (spec["runtime"].presence || defaults["runtime"].presence || "26").to_s,
          package_manager: spec["package_manager"].presence,
          timeout_minutes: Integer(spec["timeout_minutes"] || defaults["timeout_minutes"] || 30),
          browsers: Array(spec["browsers"] || defaults["browsers"]).map(&:to_s),
          config: suite_config,
          enabled: true
        )
        record.save!
        imported_suites << record
      end

      raw_schedules.each_with_index do |schedule, idx|
        next unless schedule.is_a?(Hash) && schedule["cron"].present?

        sched_name = schedule["name"].presence || (idx.zero? ? "default" : "schedule-#{idx + 1}")
        sched = @library.ecosystem_schedules.find_or_initialize_by(name: sched_name.to_s)
        sched.assign_attributes(
          cron: schedule["cron"].to_s,
          ref: schedule["branch"].presence || schedule["ref"].presence || default_branch,
          rolldown_ref: schedule["rolldown_ref"].presence,
          mode: schedule["mode"].presence || "single",
          suite_names: Array(schedule["suites"]).map(&:to_s),
          enabled: schedule.fetch("enabled", true)
        )
        sched.save!
        imported_schedules << sched
      end
    end

    { suites: imported_suites, schedule: imported_schedules.first, schedules: imported_schedules }
  rescue Psych::SyntaxError, Psych::AliasesNotEnabled, Psych::DisallowedClass, KeyError, ArgumentError, TypeError, ActiveRecord::RecordInvalid => error
    raise InvalidConfig, error.message
  end
end
