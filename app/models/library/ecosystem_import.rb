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
    schedule = parsed["schedule"].is_a?(Hash) ? parsed["schedule"] : nil

    imported_suites = []
    imported_schedule = nil

    ActiveRecord::Base.transaction do
      suites.each do |suite_name, spec|
        raise InvalidConfig, "suite #{suite_name} must be a mapping" unless spec.is_a?(Hash)

        record = @library.ecosystem_suites.find_or_initialize_by(name: suite_name.to_s)
        record.assign_attributes(
          repository_full_name: spec.fetch("repo").to_s,
          branch: spec["branch"].presence || "main",
          runtime: (spec["runtime"].presence || defaults["runtime"].presence || "26").to_s,
          package_manager: spec["package_manager"].presence,
          timeout_minutes: Integer(spec["timeout_minutes"] || defaults["timeout_minutes"] || 30),
          browsers: Array(spec["browsers"] || defaults["browsers"]).map(&:to_s),
          config: spec.slice("workdir", "isolated_dir", "before_install", "before_build", "build", "before_test", "test", "overrides", "env", "expected_failure_reason"),
          enabled: true
        )
        record.save!
        imported_suites << record
      end

      if schedule && schedule["cron"].present?
        sched = @library.ecosystem_schedules.find_or_initialize_by(name: "default")
        sched.assign_attributes(
          cron: schedule["cron"].to_s,
          ref: schedule["ref"].presence || parsed.dig("producer", "default_branch").presence || "main",
          mode: schedule["mode"].presence || "single",
          suite_names: Array(schedule["suites"]).map(&:to_s),
          enabled: schedule.fetch("enabled", true)
        )
        sched.save!
        imported_schedule = sched
      end
    end

    { suites: imported_suites, schedule: imported_schedule }
  rescue Psych::SyntaxError, KeyError, ArgumentError, TypeError, ActiveRecord::RecordInvalid => error
    raise InvalidConfig, error.message
  end
end
