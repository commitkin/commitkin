class CompatibilityEvidence
  HASH = /\A[\da-f]{64}\z/

  attr_reader :attempts

  def initialize(payload)
    @attempts = {}
    return unless valid?(payload["base"]) && valid?(payload["candidate"])

    @attempts = payload.slice("base", "candidate").transform_values do |runs|
      runs.map { |attempt| attempt_details(attempt) }
    end
  end

  def verdict
    return [ "incomplete", "setup_error" ] if @attempts.empty?

    left, right = @attempts.values_at("base", "candidate")
    return [ "incomplete", "dependencies_changed" ] unless (left + right).pluck("dependency_schema", "dependencies").uniq.one?
    return [ "incomplete", "missing_retry" ] if [ left, right ].any? { |runs| runs.first["status"] == "fail" && runs.one? }
    return [ "flaky", "unstable_failure" ] unless [ left, right ].all? { |runs| stable?(runs) }
    return [ "incomplete", "changed_failure" ] if left.first["failure"] && right.first["failure"] && left.first["failure"] != right.first["failure"]
    return [ "baseline_failure", "parent_failed" ] if left.first["failure"]
    return [ "regression", "candidate_failed" ] if right.first["failure"]
    [ "pass", nil ]
  end

  private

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
    return runs.one? if runs.first["status"] == "pass"
    runs.size == 2 && runs.last["status"] == "fail" && runs.first["failure"] == runs.last["failure"]
  end
end
