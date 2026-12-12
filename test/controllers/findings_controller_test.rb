require "test_helper"

class FindingsControllerTest < ActionDispatch::IntegrationTest
  test "marketing visitors can read every replay and follow its public evidence" do
    host! PublicHosts::MARKETING
    https!
    get root_path
    assert_select ".compatibility-home__overview a[href=?]", findings_path

    get findings_path
    assert_response :success
    assert_select "main h1", "Downstream findings"
    assert_select "main article", 10
    %w[pytest cython pandas-index chrono aws-smithy-types rust-bindgen rust-libc rust-object concurrent-ruby puma].each do |id|
      assert_select "main nav a[href=?]", "##{id}"
      assert_select "article##{id}" do
        demo = "https://github.com/commitkin/demo-#{id}/pull/1"
        assert_select "a[href=?]", demo
        assert_select "a[href^=?]", "#{demo}/checks?check_run_id="
        assert_select "a[href*='/blob/'], a[href*='/tree/']", 2
        assert_select "a[href^='https://github.com/']", 5
      end
    end
  end
end
