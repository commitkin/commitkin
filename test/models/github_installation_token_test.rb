require "test_helper"

class GitHubInstallationTokenTest < ActiveSupport::TestCase
  setup { @installation = github_installations(:one) }

  test "the installation token is reused across calls" do
    stub_github_installation_token(@installation)

    2.times { @installation.with_rest_client { } }

    assert_requested :post, "https://api.github.com/app/installations/#{@installation.github_id}/access_tokens", times: 1
  end

  test "a rejected token is evicted and the block is not repeated" do
    stub_github_installation_token(@installation)
    calls = 0

    assert_raises(Octokit::Unauthorized) do
      @installation.with_rest_client do
        calls += 1
        raise Octokit::Unauthorized
      end
    end
    @installation.with_rest_client { }

    assert_equal 1, calls
    assert_requested :post, "https://api.github.com/app/installations/#{@installation.github_id}/access_tokens", times: 2
  end
end
