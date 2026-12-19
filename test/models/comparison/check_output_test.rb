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

  test "failure includes one evidence command without a repair prompt" do
    comparison = build(:comparison, id: SecureRandom.uuid)
    summary = Comparison::CheckOutput.new(comparison).github_summary("failure")

    assert_equal 1, summary.scan("commitkin investigate --run #{comparison.id}").size
    assert_no_match(/\bpropose\b|patch|twice/i, summary)
  end

  test "a success summary counts the tested apps" do
    comparison = create(:comparison)
    2.times { execute(comparison, create(:consumer, :enabled, library: comparison.library)) }

    assert_equal I18n.t("checks.success", count: 2), Comparison::CheckOutput.new(comparison).summary("success")
  end

  test "a success summary counts internal apps without a verified test command" do
    comparison = create(:comparison)
    execute(comparison, create(:consumer, :enabled, library: comparison.library))
    create(:consumer, library: comparison.library)

    expected = "#{I18n.t("checks.success", count: 1)} #{I18n.t("checks.untested", count: 1)}"
    assert_equal expected, Comparison::CheckOutput.new(comparison).summary("success")
  end

  test "an enrolled app without a verified test command is not counted as untested" do
    comparison = create(:comparison, library: create(:library, repository: repositories(:one)))
    execute(comparison, create(:consumer, :enabled, library: comparison.library))
    app = create(:repository)
    create(:consumer, library: comparison.library, repository: app, enrollment: create(:enrollment, producer: repositories(:one), app:))

    assert_equal I18n.t("checks.success", count: 1), Comparison::CheckOutput.new(comparison).summary("success")
  end

  test "a neutral summary also counts untested apps" do
    comparison = create(:comparison)
    execute(comparison, create(:consumer, :enabled, library: comparison.library))
    create(:consumer, :enabled, library: comparison.library, state: "setup_failed")

    expected = "#{I18n.t("checks.neutral")} #{I18n.t("checks.untested", count: 1)}"
    assert_equal expected, Comparison::CheckOutput.new(comparison).summary("neutral")
  end

  test "advisory results end with their scope" do
    producer = repositories(:one)
    comparison = create(:comparison, library: create(:library, repository: producer))
    app = create(:repository, private: true)
    consumer = create(:consumer, :enabled, library: comparison.library, repository: app, enrollment: create(:enrollment, producer:, app:))
    execute(comparison, consumer, advisory: true)

    entries = Comparison::CheckOutput.new(comparison).advisory_entries.map(&:text)

    assert_equal I18n.t("checks.private_apps", count: 1, outcome: I18n.t("coverage_states.pass")), entries.first
    assert_equal I18n.t("checks.advisory_scope"), entries.last
  end

  test "advisory notices and missing coverage omit the scope" do
    comparison = create(:comparison)
    assert_equal [ I18n.t("checks.no_coverage") ], Comparison::CheckOutput.new(comparison).advisory_entries.map(&:text)

    comparison.update!(status: "conflict")
    assert_equal [ I18n.t("checks.conflict") ], Comparison::CheckOutput.new(comparison).advisory_entries.map(&:text)
  end

  private

  def execute(comparison, consumer, advisory: false)
    create(:execution, kind: "comparison", comparison:, consumer:, advisory:, status: "pass", finished_at: Time.current, candidate_sha: comparison.merge_sha)
  end
end
