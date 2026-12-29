class CompatibilityEvidence
  HASH = /\A[\da-f]{64}\z/

  RUNNER_ERRORS = %w[image_unavailable prepare_failed build_failed setup_failed package_unverified unrecognized_output
    output_limit test_timeout archive_unavailable invalid_settings invalid_inputs database_unavailable timed_out runner_error]
  RETRY_REASONS = %w[test_timeout database_unavailable missing_result]
  STATIC_RISK_LEVELS = %w[high medium low none]

  attr_reader :attempts

  def initialize(payload)
    @payload = payload
    @error = payload["error"].presence
    sides = payload.slice("base", "candidate").select { |_, runs| valid?(runs) }
    @attempts = {}
    return if sides.size < 2 && !@error

    @attempts = sides.transform_values do |runs|
      runs.map { |attempt| attempt_details(attempt) }
    end
  end

  def to_h
    evidence = @attempts.dup
    evidence["detail"] = @payload["detail"].to_s.first(1024) if @error && @payload["detail"].present?
    if (retries = @payload["retries"]).is_a?(Hash)
      reasons = retries.slice("base", "candidate").select { |_, reason| RETRY_REASONS.include?(reason) }
      evidence["retries"] = reasons if reasons.any?
    end
    if (environment = @payload["environment"]).is_a?(Hash)
      settings = environment_details(environment)
      evidence["environment"] = settings if settings.any?
    end
    if (static_risk = @payload["static_risk"]).is_a?(Hash)
      risk = static_risk_details(static_risk)
      evidence["static_risk"] = risk if risk
    end
    seconds = @payload["seconds"]
    evidence["seconds"] = seconds if seconds.is_a?(Integer) && seconds.between?(0, 7200)
    evidence
  end

  def verdict
    return [ "incomplete", RUNNER_ERRORS.include?(@error) ? @error : "runner_error" ] if @error
    return [ "incomplete", "setup_error" ] if @attempts.size < 2

    left, right = @attempts.values_at("base", "candidate")
    return [ "incomplete", "dependencies_changed" ] unless (left + right).pluck("dependency_schema", "dependencies").uniq.one?
    return [ "flaky", "unstable_failure" ] unless [ left, right ].all? { |runs| stable?(runs) }
    return [ "incomplete", "changed_failure" ] if left.first["failure"] && right.first["failure"] && left.first["failure"] != right.first["failure"]
    return [ "baseline_failure", "parent_failed" ] if left.first["failure"]
    return [ "regression", "candidate_failed" ] if right.first["failure"]
    [ "pass", nil ]
  end

  private

  def environment_details(environment)
    settings = environment.slice("image", "postgres", "platform", "prepared_platform", "postgres_platform").select do |_, value|
      value.is_a?(String) && value.present? && value.bytesize <= 128
    end
    %w[image_config prepared_image prepared_config prepared_files_v1 prepared_runtime_v1 postgres_config].each do |key|
      value = environment[key]
      settings[key] = value if value.is_a?(String) && value.match?(/\Asha256:[0-9a-f]{64}\z/)
    end
    settings
  end

  def valid?(runs)
    runs.is_a?(Array) && runs.length.in?(1..2) && runs.all? do |attempt|
      attempt.is_a?(Hash) && digest?(attempt["artifact"]) &&
        (!attempt.key?("dependency_schema") || attempt["dependency_schema"].is_a?(String) && attempt["dependency_schema"].match?(/\A[a-z0-9-]{1,64}\z/)) &&
        attempt["installed"] == attempt["artifact"] && digest?(attempt["dependencies"]) &&
        (attempt["status"] == "pass" && attempt["failure"].nil? ||
          attempt["status"] == "fail" && attempt["failure"].is_a?(String) && attempt["failure"].present?)
    end && runs.pluck("artifact").uniq.one?
  end

  def digest?(value)
    value.is_a?(String) && HASH.match?(value)
  end

  def attempt_details(attempt)
    fields = attempt.slice("status", "failure", "artifact", "installed", "dependencies", "dependency_schema")
    fields["selected_version"] = attempt["selected_version"] if attempt["selected_version"].is_a?(String)
    %w[tests assertions skipped].each do |key|
      count = attempt[key]
      fields[key] = count if count.is_a?(Integer) && count.between?(0, 2**31 - 1)
    end
    if attempt["locations"].is_a?(Array)
      fields["locations"] = attempt["locations"].grep(String).first(5)
    end
    fields
  end

  def stable?(runs)
    runs.pluck("status", "failure").uniq.one?
  end

  def static_risk_details(static_risk)
    level = static_risk["level"]
    return unless level.is_a?(String) && STATIC_RISK_LEVELS.include?(level)

    details = { "level" => level }
    score = static_risk["score"]
    details["score"] = score.to_f.round(2) if score.is_a?(Numeric) && score.to_f.finite? && score >= 0
    rank = static_risk["priority_rank"]
    details["priority_rank"] = rank if rank.is_a?(Integer) && rank.between?(1, 10_000)

    { "matched_changes" => 10, "matched_packages" => 10, "prioritized_packages" => 10, "reasons" => 5 }.each do |key, limit|
      values = static_risk[key]
      next unless values.is_a?(Array)

      cleaned = values.select { it.is_a?(String) && it.present? && it.bytesize <= 200 }.first(limit)
      details[key] = cleaned if cleaned.any?
    end
    %w[dedup_reason canonical_module].each do |key|
      value = static_risk[key]
      details[key] = value if value.is_a?(String) && value.present? && value.bytesize <= 200
    end
    details
  end
end
