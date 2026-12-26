require "test_helper"

class FindingsTest < ActionView::TestCase
  test "only recorded stages appear in the comparison" do
    view.lookup_context.prefixes << "application"
    render partial: "findings/comparison", locals: { observations: { base: "passed", candidate: "failed", control: "passed" } }

    assert_select "dt", count: 3
    assert_select "dt", text: I18n.t("findings.comparison.retry"), count: 0
    assert_select ".badge--fail", count: 1
  end

  test "the patch viewer escapes file names and source code" do
    source = "--- a/<img>\n+++ b/<img>\n@@ -1 +1 @@\n-old\n+<script>alert(1)</script>\n"
    render partial: "findings/patch", locals: { patch: FindingPatch.new(source) }

    assert_select ".patch img, .patch script", count: 0
    assert_select ".patch__path", "<img>"
    assert_select ".patch__addition code", "<script>alert(1)</script>"
    assert_equal source, css_select(".patch__raw").sole.text
  end

  test "an unsupported patch shows escaped, copyable raw text" do
    source = "<script>unexpected</script>\n"
    render partial: "findings/patch", locals: { patch: FindingPatch.new(source) }

    assert_select ".patch table, .patch script", count: 0
    assert_equal source, css_select(".patch__raw:not([hidden])[data-clipboard-target=source]").sole.text
  end

  test "one package can list multiple findings" do
    view.lookup_context.prefixes << "application"
    @count = 3
    @investigations = { puma: { outcome: "verified_local" }, "puma-second": { outcome: "review_required" } }
    @groups = { "Ruby" => { "Puma" => [
      { id: "puma", headline: "Shutdown change" },
      { id: "puma-second", headline: "Second finding" },
      { id: "puma-third", headline: "Third finding" }
    ] } }

    render template: "findings/index"

    assert_select ".eyebrow", "3 historical replays"
    assert_select "#puma .findings__investigation" do
      assert_select "a[href=?][aria-label=?]", finding_path("puma", anchor: "investigation"), "Investigation for Shutdown change", text: "Investigation"
      assert_select ".badge--pass", "Verified locally"
    end
    assert_select "#puma-second .badge--caution", "Review required"
    assert_select "#puma-second .findings__investigation a[href=?]", finding_path("puma-second", anchor: "investigation"), text: "Investigation"
    assert_select "#puma-third .findings__investigation", count: 0
    assert_select "nav a[href='#language-ruby']", "Ruby (3)"
    assert_select "h3", text: "Puma", count: 1
    assert_select "li a[href=?]", finding_path("puma"), text: "Shutdown change"
    assert_select "li a[href=?]", finding_path("puma-second"), text: "Second finding"
  end
end
