require "test_helper"

class PublicGoSymbolGapJobTest < ActiveSupport::TestCase
  test "delegates symbol gap lookup to the library" do
    library = build_stubbed(:library, ecosystem: "go", name: "example.org/prices", manifest_path: "go.mod")
    symbols = [ "example.org/prices.New" ]

    mock = Minitest::Mock.new
    mock.expect(:call, [], [ symbols ])
    library.stub(:lookup_symbol_gaps!, mock) do
      PublicGoSymbolGapJob.perform_now(library, symbols:)
    end
    assert_mock mock
  end
end
