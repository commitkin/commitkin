require "test_helper"

class LockfileScanTest < ActiveSupport::TestCase
  setup do
    @installation = github_installations(:one)
    @library = create(:library, repository: repositories(:one), name: "billing")
    @app = create(:repository, github_installation: @installation, default_branch: "main")
    stub_github_installation_token(@installation)
  end

  test "records direct and transitive consumers from every lockfile, then skips an unchanged branch" do
    stub_branch("a" * 40)
    tree = stub_tree("a" * 40, "Gemfile.lock" => "1" * 40, "engines/admin/Gemfile.lock" => "2" * 40, "README.md" => "3" * 40)
    stub_blob("1" * 40, direct: true)
    stub_blob("2" * 40, direct: false)

    @app.scan_lockfiles
    assert_equal [ [ "Gemfile.lock", true ], [ "engines/admin/Gemfile.lock", false ] ], @app.consumers.pluck(:lockfile, :direct).sort

    @app.reload.scan_lockfiles
    assert_requested tree, times: 1
  end

  test "lockfiles that no longer use the gem remove their consumers" do
    stub_branch("a" * 40)
    stub_tree("a" * 40, "Gemfile.lock" => "1" * 40)
    stub_blob("1" * 40, direct: true)
    @app.scan_lockfiles

    stub_branch("b" * 40)
    stub_tree("b" * 40, {})
    @app.reload.scan_lockfiles

    assert_empty @app.consumers
  end

  private

  def stub_branch(sha)
    stub_request(:get, "https://api.github.com/repos/#{@app.full_name}/branches/main").to_return_json(body: { commit: { sha: } })
  end

  def stub_tree(sha, files)
    stub_request(:get, "https://api.github.com/repos/#{@app.full_name}/git/trees/#{sha}").with(query: { recursive: "true" })
      .to_return_json(body: { truncated: false, tree: files.map { |path, blob| { path:, sha: blob, type: "blob", mode: "100644" } } })
  end

  def stub_blob(sha, direct:)
    lock = "GEM\n  remote: https://rubygems.org/\n  specs:\n    billing (2.1)\n\nPLATFORMS\n  ruby\n\nDEPENDENCIES\n#{"  billing\n" if direct}"
    stub_request(:get, "https://api.github.com/repos/#{@app.full_name}/git/blobs/#{sha}").to_return_json(body: { content: Base64.strict_encode64(lock) })
  end
end
