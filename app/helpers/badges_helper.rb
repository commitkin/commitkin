module BadgesHelper
  CHECK_TONES = { "success" => "pass", "failure" => "fail", "neutral" => "caution", "cancelled" => "muted", "in_progress" => "pending" }.freeze
  CONSUMER_TONES = { "discovered" => "muted", "verifying" => "pending", "enabled" => "pass", "setup_failed" => "fail" }.freeze
  EXECUTION_TONES = { "pending" => "pending", "pass" => "pass", "regression" => "fail", "observed_failure" => "fail", "baseline_failure" => "caution",
    "flaky" => "caution", "incomplete" => "caution" }.freeze
  INVESTIGATION_TONES = { "verified_local" => "pass", "review_required" => "caution", "provenance_changed" => "caution" }.freeze
  TEST_TONES = { "pass" => "pass", "fail" => "fail" }.freeze
  ENROLLMENT_TONES = { "awaiting_producer" => "pending", "awaiting_consumer" => "pending", "active" => "pass", "inactive" => "caution" }.freeze
  RECIPE_ADMISSION_TONES = {
    "deterministic" => "pass",
    "quarantine" => "caution",
    "micro_slice" => "caution",
    "ai_turn_1" => "muted",
    "ai_turn_2" => "muted",
    "ai_turn_3" => "muted",
    "manual" => "muted"
  }.freeze

  # Each badge pairs a tone with a text label, so color is never the only cue.
  def check_badge(conclusion)
    render "badge", tone: CHECK_TONES.fetch(conclusion), label: t("checks.conclusions.#{conclusion}")
  end

  def consumer_state_badge(state)
    render "badge", tone: CONSUMER_TONES.fetch(state), label: t("coverage_states.#{state}")
  end

  def execution_badge(status)
    render "badge", tone: EXECUTION_TONES.fetch(status), label: t("coverage_states.#{status}")
  end

  def test_outcome_badge(status)
    render "badge", tone: TEST_TONES.fetch(status), label: t("test_outcomes.#{status}")
  end

  def investigation_badge(investigation)
    outcome = investigation.fetch(:outcome)
    label = t("findings.investigation.#{investigation.fetch(:badge, outcome)}")
    render "badge", tone: INVESTIGATION_TONES.fetch(outcome), label:
  end

  def enrollment_badge(status)
    render "badge", tone: ENROLLMENT_TONES.fetch(status), label: t("enrollment_statuses.#{status}")
  end

  def verified_recipe_badge(label: t("setup_recipes.shared.verified_badge"))
    render "badge", tone: "pass", label:
  end

  def recipe_admission_badge(admitted_via)
    render "badge", tone: RECIPE_ADMISSION_TONES.fetch(admitted_via),
      label: t("setup_recipes.admission_stages.#{admitted_via}")
  end
end
