require "test_helper"

class GoPublicDiscoveryTest < ActiveSupport::TestCase
  setup do
    @producer = repositories(:one)
    @library = create(:library, repository: @producer, ecosystem: "go", name: "example.org/prices", manifest_path: "go.mod")
    stub_github_installation_token(@producer.github_installation)
  end

  test "reads declared go.mod paths (including /v2, vanity, and case), deduplicates clones/mirrors, and selects diverse consumers" do
    dismissed = create(:public_consumer_suggestion, library: @library, repository_full_name: "dismissed/app", dismissed_at: 1.day.ago)

    real_cli_mod = "module github.com/owner/real-cli\n\ngo 1.24\n\nrequire example.org/prices v1.0.0\n"
    mirror_mod = "module github.com/owner/real-cli\n\ngo 1.24\n\nrequire example.org/prices v1.0.0\n"
    cloner_mod = "module github.com/cloner/renamed-cli\n\ngo 1.24\n\nrequire example.org/prices v1.0.0\n"
    vanity_mod = "module vanity.example/Formatter/v2\n\ngo 1.24\n\nrequire example.org/prices v1.0.0\n"

    proxy = stub_proxy_client({
      "example.org/prices" => {
        version: "v1.0.0",
        go_mod: "module example.org/prices\n\ngo 1.24\n",
        files: { "prices.go" => "package prices\nfunc Calculate() {}\nfunc Format() {}\nfunc Currency() {}\n" }
      },
      "github.com/owner/real-cli" => {
        version: "v1.1.0",
        repo: "owner/real-cli",
        go_mod: real_cli_mod,
        files: {
          "main.go" => "package main\nimport \"example.org/prices\"\nfunc Run() { prices.Calculate() }\n",
          "main_test.go" => shared_test_file(%w[TestOne TestTwo TestThree TestFour TestFive TestSix])
        }
      },
      "github.com/cloner/renamed-cli" => {
        version: "v1.0.0",
        repo: "cloner/renamed-cli",
        go_mod: cloner_mod,
        files: {
          "main.go" => "package main\nimport \"example.org/prices\"\nfunc Run() { prices.Calculate() }\n",
          "main_test.go" => shared_test_file(%w[TestOne TestTwo TestThree TestFour TestFive TestOther])
        }
      },
      "vanity.example/Formatter/v2" => {
        version: "v2.9.0",
        repo: "niche/formatter",
        source: "proxy_origin",
        go_mod: vanity_mod,
        files: {
          "fmt.go" => "package formatter\nimport \"example.org/prices\"\nfunc Render() { prices.Format(); prices.Currency() }\n",
          "fmt_test.go" => "package formatter\nimport \"testing\"\nfunc TestRender(t *testing.T) { Render() }\n"
        }
      }
    })

    deps_dev = stub_deps_dev_client(
      "vanity.example/Formatter/v2" => DepsDevClient::ProjectMetadata.new(
        source_repo: "niche/formatter", stars_count: 210, forks_count: 15, scorecard_score: 7.5
      )
    )

    stub_request(:get, "https://api.github.com/search/code")
      .with(query: hash_including(q: %("example.org/prices" filename:go.mod)))
      .to_return_json(body: {
        items: [
          # Mirror appears BEFORE canonical owner to verify canonical owner still wins after deferred dedup!
          { path: "go.mod", repository: { full_name: "mirror/detached-copy", fork: false, private: false } },
          { path: "v2/go.mod", repository: { full_name: "niche/formatter", fork: false, private: false } },
          { path: "go.mod", repository: { full_name: "owner/real-cli", fork: false, private: false } },
          { path: "go.mod", repository: { full_name: "cloner/renamed-cli", fork: false, private: false } }
        ]
      })

    {
      [ "niche/formatter", "v2/go.mod" ] => vanity_mod,
      [ "owner/real-cli", "go.mod" ] => real_cli_mod,
      [ "mirror/detached-copy", "go.mod" ] => mirror_mod,
      [ "cloner/renamed-cli", "go.mod" ] => cloner_mod
    }.each do |(repo, manifest_path), content|
      stub_request(:get, "https://api.github.com/repos/#{repo}/contents/#{manifest_path}")
        .to_return_json(body: { type: "file", content: Base64.strict_encode64(content) })
    end

    {
      "owner/real-cli" => 500,
      "mirror/detached-copy" => 900,
      "cloner/renamed-cli" => 300,
      "niche/formatter" => 180
    }.each do |repo, stars|
      stub_request(:get, "https://api.github.com/repos/#{repo}")
        .to_return_json(body: { full_name: repo, stargazers_count: stars, private: false, archived: false, fork: false })
    end

    suggestions = GoPublicDiscovery.new(@library, limit: 5, proxy_client: proxy, deps_dev_client: deps_dev).refresh!

    assert_equal %w[niche/formatter owner/real-cli], suggestions.map(&:repository_full_name).sort
    assert_not_includes suggestions.map(&:repository_full_name), "mirror/detached-copy"
    assert_not_includes suggestions.map(&:repository_full_name), "cloner/renamed-cli"
    assert dismissed.reload.dismissed?
    assert @library.reload.public_discovery_refreshed_at.present?

    formatter = suggestions.find { it.repository_full_name == "niche/formatter" }
    assert_equal "vanity.example/Formatter/v2", formatter.canonical_module
    assert_equal "proxy_origin", formatter.vanity_source
    assert_equal 210, formatter.stars
    assert_includes formatter.symbols, "example.org/prices.Format"
    assert_includes formatter.symbols, "example.org/prices.Currency"
    assert formatter.reasons.any? { it.include?("OpenSSF Scorecard 7.5/10") }
  end

  test "skips discovery for private Go repositories" do
    @producer.update!(private: true)

    assert_equal [], GoPublicDiscovery.new(@library).refresh!
    assert_nil @library.reload.public_discovery_refreshed_at
  end

  private

  def shared_test_file(names)
    body = names.map { "func #{it}(t *testing.T) { Run() }" }.join("\n")
    "package main\nimport \"testing\"\n#{body}\n"
  end

  def stub_proxy_client(modules)
    client = Object.new
    client.define_singleton_method(:latest_version) { |mod| modules.dig(mod, :version) }
    client.define_singleton_method(:resolve_vanity_repo) do |mod, _ver|
      entry = modules[mod]
      next unless entry && entry[:repo]

      { repository: entry[:repo], source: entry[:source] || "github_path" }
    end
    client.define_singleton_method(:fetch_module_sources) do |mod, _ver|
      entry = modules.fetch(mod) { raise GoProxyClient::Error, "not found" }
      GoProxyClient::ModuleSources.new(go_mod: entry[:go_mod], files: entry[:files], stats: {})
    end
    client
  end

  def stub_deps_dev_client(map)
    empty = DepsDevClient::ProjectMetadata.new(source_repo: nil, stars_count: 0, forks_count: 0, scorecard_score: 0.0)
    client = Object.new
    client.define_singleton_method(:module_metadata) { |mod, _ver| map.fetch(mod, empty) }
    client
  end
end
