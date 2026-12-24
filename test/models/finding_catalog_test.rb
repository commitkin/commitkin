require "test_helper"

class FindingCatalogTest < ActiveSupport::TestCase
  setup { @catalog = FindingCatalog.new }

  test "all pages return each published replay once with its original evidence and qualifications" do
    cases = I18n.t!("findings.cases")
    pages = (1..(cases.size / 10.0).ceil).map { @catalog.search(page: it) }
    assert_nil pages.last[:next_page]
    assert_equal cases.pluck(:id).sort, pages.flat_map { it[:results] }.pluck(:id).sort
    cases.each do |finding|
      details = @catalog.details(id: finding[:id])
      assert_equal finding.slice(:observations, :links, :scope, :fix), details.slice(:observations, :links, :scope, :fix)
      investigation = I18n.t!("findings.investigations")[finding[:id].to_sym]
      if investigation
        assert_equal investigation[:outcome], details[:outcome]
        assert_equal I18n.t!("findings.investigation.#{investigation[:badge] || investigation[:outcome]}"), details[:qualification]
        assert_equal investigation[:diagnosis], details[:investigation][:diagnosis]
      else
        assert_equal "comparison_only", details[:outcome]
        assert_not details.key?(:investigation)
      end
    end
  end

  test "case insensitive filters and relevance rank exact package names before other text" do
    result = @catalog.search(query: "pytest", language: "PYTHON")
    assert_equal "pytest", result[:results].first[:package].downcase
    assert_equal @catalog.cases.size - @catalog.investigations.size, @catalog.search(outcome: "comparison_only")[:total]
    changed = @catalog.investigations.select { |_, record| record[:outcome] == "provenance_changed" }
    assert_equal changed.size, @catalog.search(outcome: "provenance_changed")[:total]
    assert_empty @catalog.search(query: "no-such-package")[:results]
    assert_equal "click-typer", @catalog.search(query: "usage", package: "CLICK", downstream: "typer")[:results].sole[:id]
  end
end
