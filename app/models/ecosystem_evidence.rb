class EcosystemEvidence
  def initialize(execution, payload)
    @execution = execution
    @payload = payload
    result = payload["ecosystem_result"]
    @result = result.is_a?(Hash) ? result : {}
    attempts = @result["attempts"]
    @attempts = attempts.is_a?(Array) && attempts.all?(Hash) ? attempts : []
  end

  def verdict
    return [ "incomplete", "runner_error" ] if @payload["error"].present?
    return [ "incomplete", "package_unverified" ] unless verified?

    if @execution.execution_mode == "single"
      case @attempts.first["status"]
      when "passed" then [ "pass", nil ]
      when "test_failure", "build_failure" then [ "observed_failure", nil ]
      end
    else
      differential_verdict
    end
  end

  def to_h
    data = { "verdict" => @result["verdict"].to_s.first(64), "detail" => @payload["detail"].to_s.first(1024) }
    seconds = @payload["seconds"]
    data["seconds"] = seconds if seconds.is_a?(Integer) && seconds.between?(0, 7200)
    return data unless verified?

    data["inputs"] = @result.slice("repository", "revision")
    data["packages"] = @attempts.find { it["side"] == "candidate" }.fetch("packages").index_with(true)
    @attempts.each do |attempt|
      side = %w[base rollback].include?(attempt["side"]) ? "base" : "candidate"
      entry = attempt.slice("producer", "digest", "revisions", "signature", "phase")
      entry["status"] = attempt["status"] == "passed" ? "pass" : "fail"
      entry["failure"] = attempt["detail"].to_s.first(512) if entry["status"] == "fail"
      (data[side] ||= []) << entry
    end
    data
  end

  private

  def verified?
    return false unless @result["suite"] == @execution.ecosystem_suite.name && @result["revision"].to_s.match?(/\A[0-9a-f]{40}\z/)
    return false unless @result["repository"].to_s.match?(EcosystemSuite::REPO_FORMAT)

    sides = @attempts.pluck("side")
    if @execution.execution_mode == "single"
      return false unless sides == [ "candidate" ]
    else
      return false unless [ %w[base candidate], %w[base candidate repeat], %w[base candidate repeat rollback] ].include?(sides)
    end

    @attempts.all? do |attempt|
      sha = %w[base rollback].include?(attempt["side"]) ? @execution.base_sha : @execution.candidate_sha
      attempt["producer"] == sha && attempt["digest"].is_a?(String) && attempt["digest"].present? &&
        attempt["revisions"].to_s.match?(CompatibilityEvidence::HASH) && attempt["revisions"] == @attempts.first["revisions"] &&
        attempt["packages"].is_a?(Array) && attempt["packages"].any? && attempt["packages"].all?(String) &&
        %w[passed test_failure build_failure].include?(attempt["status"])
    end
  end

  def differential_verdict
    base, candidate, repeat, rollback = @attempts
    return [ "baseline_failure", nil ] unless base["status"] == "passed"
    return [ "pass", nil ] if candidate["status"] == "passed" && !repeat
    return [ "flaky", nil ] if repeat && repeat["status"] == "passed" && repeat["digest"] == candidate["digest"]

    if rollback && rollback["status"] == "passed" && rollback["digest"] == base["digest"] &&
        candidate["signature"].to_s.match?(/\A[0-9a-f]{24}\z/) && candidate["phase"].present? &&
        candidate.slice("status", "digest", "phase", "signature") == repeat.slice("status", "digest", "phase", "signature") &&
        %w[confirmed_regression build_regression].include?(@result["verdict"])
      [ "regression", nil ]
    else
      [ "incomplete", "missing_result" ]
    end
  end
end
