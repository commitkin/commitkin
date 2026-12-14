require "test_helper"

class FindingsTest < ActionView::TestCase
  test "one package can list multiple findings" do
    @groups = { "Ruby" => { "Puma" => [
      { id: "puma", headline: "Shutdown change" },
      { id: "puma-second", headline: "Second finding" }
    ] } }

    render template: "findings/index"

    assert_select "nav a[href='#language-ruby']", "Ruby (2)"
    assert_select "h3", text: "Puma", count: 1
    assert_select "li a[href=?]", finding_path("puma"), text: "Shutdown change"
    assert_select "li a[href=?]", finding_path("puma-second"), text: "Second finding"
  end
end
