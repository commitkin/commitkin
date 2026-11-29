require "test_helper"

class Comparison::CheckOutputTest < ActiveSupport::TestCase
  test "a conflicting merge explains that it could not be tested" do
    comparison = create(:comparison, status: "conflict")

    assert_equal I18n.t("checks.conflict"), Comparison::CheckOutput.new(comparison).summary
  end

  test "a neutral comparison without internal executions reports missing coverage" do
    comparison = create(:comparison)

    assert_equal I18n.t("checks.no_coverage"), Comparison::CheckOutput.new(comparison).summary("neutral")
  end

  test "other conclusions use their own summary" do
    comparison = create(:comparison)
    create(:execution, comparison:, consumer: create(:consumer, :enabled, library: comparison.library), kind: "comparison")

    assert_equal I18n.t("checks.neutral"), Comparison::CheckOutput.new(comparison).summary("neutral")
    assert_equal I18n.t("checks.failure"), Comparison::CheckOutput.new(comparison).summary("failure")
  end
end
