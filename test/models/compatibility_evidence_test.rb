require "test_helper"

class CompatibilityEvidenceTest < ActiveSupport::TestCase
  test "matching digests with different dependency schemas do not establish stable dependencies" do
    legacy = JSON.parse(file_fixture("runner-verdicts.json").read).fetch("attempts").fetch("pass")
    current = legacy.merge("dependency_schema" => "rubygems-v2")
    report = CompatibilityEvidence.new("base" => [ legacy ], "candidate" => [ current ])
    assert_equal [ "incomplete", "dependencies_changed" ], report.verdict

    malformed = current.merge("dependency_schema" => [ "rubygems-v2" ])
    assert_empty CompatibilityEvidence.new("base" => [ malformed ], "candidate" => [ malformed ]).attempts
  end

  test "numeric fingerprints cannot be serialized as verified package evidence" do
    pass = JSON.parse(file_fixture("runner-verdicts.json").read).fetch("attempts").fetch("pass")
    numeric = pass.merge("dependencies" => 10**63)
    report = CompatibilityEvidence.new("base" => [ numeric ], "candidate" => [ numeric ])

    assert_equal [ "incomplete", "setup_error" ], report.verdict
    assert_empty report.attempts
  end

  test "reports retain only supported evidence and well-formed optional diagnostics" do
    pass = JSON.parse(file_fixture("runner-verdicts.json").read).fetch("attempts").fetch("pass")
    locations = (1..6).map { "test/request.rb:#{it}" }
    attempt = pass.merge("tests" => 6, "skipped" => 0, "assertions" => -1, "locations" => [ nil, *locations ],
      "selected_version" => [ "bad" ], "extra" => "unexpected")
    report = CompatibilityEvidence.new("base" => [ attempt ], "candidate" => [ pass.merge("selected_version" => "1.2.3") ],
      "retries" => { "base" => "test_timeout", "candidate" => "bad", "other" => "missing_result" },
      "environment" => { "image" => "a" * 129, "postgres" => false, "image_config" => "ruby:latest", "prepared_image" => "tag", "prepared_config" => [], "prepared_platform" => false,
        "prepared_files_v1" => "invalid", "prepared_runtime_v1" => {}, "postgres_config" => 123, "other" => "ignored" })

    evidence = report.to_h
    assert_equal pass.merge("tests" => 6, "skipped" => 0, "locations" => locations.first(5)), evidence.fetch("base").sole
    assert_equal "1.2.3", evidence.fetch("candidate").sole.fetch("selected_version")
    assert_equal({ "base" => "test_timeout" }, evidence["retries"])
    assert_not evidence.key?("environment")
  end

  test "unknown and legacy runner errors are recorded as runner errors" do
    %w[execution_error something_new].each do |code|
      assert_equal [ "incomplete", "runner_error" ], CompatibilityEvidence.new("error" => code).verdict
    end
  end

  test "runner errors override any completed attempts and keep only verified sides" do
    attempts = JSON.parse(file_fixture("runner-verdicts.json").read).fetch("attempts")
    payload = { "base" => [ attempts.fetch("pass") ], "candidate" => [ attempts.fetch("fail") ], "error" => "timed_out" }

    assert_equal [ "incomplete", "timed_out" ], CompatibilityEvidence.new(payload).verdict
    payload["candidate"] = [ attempts.fetch("wrong") ]
    assert_equal payload.slice("base"), CompatibilityEvidence.new(payload).to_h
  end

  test "grades the shared runner evidence cases" do
    fixture = JSON.parse(file_fixture("runner-verdicts.json").read)
    fixture.fetch("cases").each do |example|
      payload = example.slice("base", "candidate").transform_values do |names|
        names.map { |name| fixture.fetch("attempts").fetch(name) }
      end
      assert_equal [ example.fetch("verdict"), example.fetch("reason").presence ], CompatibilityEvidence.new(payload).verdict, example.fetch("name")
    end
  end

  test "static risk metadata is sanitized and never alters the execution verdict" do
    pass = JSON.parse(file_fixture("runner-verdicts.json").read).fetch("attempts").fetch("pass")
    changes = (1..12).map { "github.com/gdamore/tcell/v3.Sym#{it}" }
    report = CompatibilityEvidence.new(
      "base" => [ pass ],
      "candidate" => [ pass ],
      "static_risk" => {
        "level" => "high",
        "score" => 12.345,
        "priority_rank" => 1,
        "matched_changes" => [ "", *changes, "x" * 201 ],
        "matched_packages" => [ "github.com/eugenioenko/ttt/internal/term" ],
        "prioritized_packages" => [ "github.com/eugenioenko/ttt/internal/term" ],
        "reasons" => [ "interface Screen added SetPointerShape" ],
        "canonical_module" => "github.com/eugenioenko/ttt",
        "extra" => "ignored"
      }
    )

    assert_equal [ "pass", nil ], report.verdict
    risk = report.to_h.fetch("static_risk")
    assert_equal "high", risk["level"]
    assert_equal 12.35, risk["score"]
    assert_equal 1, risk["priority_rank"]
    assert_equal changes.first(10), risk["matched_changes"]
    assert_equal [ "github.com/eugenioenko/ttt/internal/term" ], risk["prioritized_packages"]
    assert_not risk.key?("extra")

    malformed = CompatibilityEvidence.new("base" => [ pass ], "candidate" => [ pass ], "static_risk" => { "level" => "critical" })
    assert_equal [ "pass", nil ], malformed.verdict
    assert_not malformed.to_h.key?("static_risk")
  end
end
