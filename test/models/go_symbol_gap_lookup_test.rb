require "test_helper"

class GoSymbolGapLookupTest < ActiveSupport::TestCase
  setup do
    @producer = repositories(:one)
    @library = create(:library, repository: @producer, ecosystem: "go", name: "github.com/spf13/cobra", manifest_path: "go.mod")
    stub_github_installation_token(@producer.github_installation)
  end

  test "finds public test callers for uncovered exported symbols and caches repeat lookups" do
    search_stub = stub_request(:get, "https://api.github.com/search/code")
      .with(query: hash_including(q: %("github.com/spf13/cobra" "ExecuteContext" language:Go path:*_test.go)))
      .to_return_json(body: {
        items: [
          { path: "cmd_test.go", repository: { full_name: "#{@producer.owner}/internal", fork: false, private: false } },
          { path: "vendor/x/y_test.go", repository: { full_name: "vend/app", fork: false, private: false } },
          { path: "cli/run_test.go", repository: { full_name: "acme/cli-tool", fork: false, private: false } }
        ]
      })

    stub_request(:get, "https://api.github.com/repos/acme/cli-tool")
      .to_return_json(body: { full_name: "acme/cli-tool", stargazers_count: 420, private: false, archived: false, fork: false })

    with_memory_cache do
      first = nil
      assert_turbo_stream_broadcasts(@library) do
        perform_enqueued_jobs do
          first = GoSymbolGapLookup.new(@library).lookup!([ "github.com/spf13/cobra.Command.ExecuteContext" ])
        end
      end
      assert_equal 1, first.size
      assert_equal "acme/cli-tool", first.first.repository_full_name
      assert first.first.symbol_gap?
      assert_equal [ "github.com/spf13/cobra.Command.ExecuteContext" ], first.first.matched_gap_symbols

      # Repeat lookup hits Rails.cache and issues 0 extra GitHub search requests.
      second = GoSymbolGapLookup.new(@library).lookup!([ "github.com/spf13/cobra.Command.ExecuteContext" ])
      assert_equal 1, second.size
      assert_requested search_stub, times: 1
    end
  end

  test "stops cleanly on GitHub rate limits without spinning" do
    search_stub = stub_request(:get, "https://api.github.com/search/code")
      .with(query: hash_including({}))
      .to_return(status: 403, headers: { "X-RateLimit-Remaining" => "0" }, body: { message: "API rate limit exceeded" }.to_json)

    with_memory_cache do
      results = GoSymbolGapLookup.new(@library).lookup!([
        "github.com/spf13/cobra.Command.ExecuteContext",
        "github.com/spf13/cobra.Command.GenBashCompletionV2"
      ])
      assert_equal [], results
      assert_requested search_stub, times: 1
    end
  end

  test "does not run for private Go libraries" do
    @producer.update!(private: true)

    assert_equal [], GoSymbolGapLookup.new(@library).lookup!([ "github.com/spf13/cobra.Command.ExecuteContext" ])
  end
end
