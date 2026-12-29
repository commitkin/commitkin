require "test_helper"

class PublicGoDiscoveryJobTest < ActiveSupport::TestCase
  test "delegates public consumer refresh to the library" do
    library = build_stubbed(:library, ecosystem: "go", name: "example.org/prices", manifest_path: "go.mod")

    assert_called(library, :refresh_public_consumers!) do
      PublicGoDiscoveryJob.perform_now(library)
    end
  end
end
