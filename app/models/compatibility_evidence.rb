class CompatibilityEvidence
  HASH = /\A[\da-f]{64}\z/

  def initialize(payload)
    @payload = payload
  end

  def verdict
    left, right = %w[base candidate].map { |side| @payload[side] }
    return [ "incomplete", "setup_error" ] unless [ left, right ].all? { |runs| valid?(runs) }
    return [ "incomplete", "dependencies_changed" ] unless (left + right).pluck("dependencies").uniq.one?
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
      attempt.is_a?(Hash) && HASH.match?(attempt["artifact"].to_s) &&
        attempt["installed"] == attempt["artifact"] && HASH.match?(attempt["dependencies"].to_s) &&
        (attempt["status"] == "pass" && attempt["failure"].nil? ||
          attempt["status"] == "fail" && attempt["failure"].is_a?(String) && attempt["failure"].present?)
    end && runs.pluck("artifact").uniq.one?
  end

  def stable?(runs)
    return runs.one? if runs.first["status"] == "pass"
    runs.size == 2 && runs.last["status"] == "fail" && runs.first["failure"] == runs.last["failure"]
  end
end
