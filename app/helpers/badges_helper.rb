module BadgesHelper
  CHECK_TONES = { "success" => "pass", "failure" => "fail", "neutral" => "caution", "cancelled" => "muted", "in_progress" => "pending" }.freeze

  # A GitHub Check conclusion as a badge. The label is always text, so color is never the only cue.
  def check_badge(conclusion)
    render "badge", tone: CHECK_TONES.fetch(conclusion), label: t("checks.conclusions.#{conclusion}")
  end
end
