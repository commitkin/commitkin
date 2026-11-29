require "test_helper"

class ErrorPagesTest < ActiveSupport::TestCase
  test "static error pages are branded and work without the app" do
    %w[400 404 406-unsupported-browser 422 500].each do |name|
      html = Rails.public_path.join("#{name}.html").read
      assert_includes html, '<html lang="en">', name
      assert_includes html, 'src="/icon.svg"', name
      assert_includes html, '<meta name="robots" content="noindex">', name
      assert_no_match(/stylesheets|javascript/, html, name)
    end
  end
end
