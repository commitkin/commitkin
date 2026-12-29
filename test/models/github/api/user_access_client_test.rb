require "test_helper"

class GitHub::API::UserAccessClientTest < ActiveSupport::TestCase
  setup do
    @client = GitHub::API::UserAccessClient.new("gho_test")
    @headers = { "Authorization" => "token gho_test" }
  end

  test "installation_ids paginates via Link headers and filters by app_id" do
    stub_request(:get, "https://api.github.com/user/installations").with(query: { per_page: "100" }, headers: @headers)
      .to_return_json(
        body: { installations: [ { id: 10, app_id: 42 }, { id: 11, app_id: 99 } ] },
        headers: { "Link" => '<https://api.github.com/user/installations?per_page=100&page=2>; rel="next", <https://api.github.com/user/installations?per_page=100&page=3>; rel="last"' }
      )
    stub_request(:get, "https://api.github.com/user/installations").with(query: { per_page: "100", page: "2" }, headers: @headers)
      .to_return_json(body: { installations: [ { id: 12, app_id: 42 } ] })
    stub_request(:get, "https://api.github.com/user/installations").with(query: { per_page: "100", page: "3" }, headers: @headers)
      .to_return_json(body: { installations: [ { id: 13, app_id: 42 } ] })

    assert_equal [ 10, 12, 13 ], @client.installation_ids(app_id: 42)
  end

  test "installation_ids follows next links without a last page" do
    url = "https://api.github.com/user/installations"
    stub_request(:get, "#{url}?per_page=100").to_return_json(
      body: { installations: [ { id: 1, app_id: 42 } ] },
      headers: { "Link" => %(<#{url}?page=2&per_page=100>; rel="next") })
    stub_request(:get, "#{url}?per_page=100&page=2").to_return_json(
      body: { installations: [ { id: 2, app_id: 99 } ] },
      headers: { "Link" => %(<#{url}?page=3&per_page=100>; rel="next") })
    stub_request(:get, "#{url}?per_page=100&page=3").to_return_json(body: { installations: [ { id: 3, app_id: 42 } ] })

    assert_equal [ 1, 3 ], @client.installation_ids(app_id: 42)
  end

  test "repository discovery and combined refresh follow next links beyond speculative pages" do
    url = "https://api.github.com/user/installations/100/repositories"
    requests = (1..4).map do |page|
      headers = page < 4 ? { "Link" => %(<#{url}?per_page=100&page=#{page + 1}>; rel="next") } : {}
      query = { per_page: "100" }
      query[:page] = page.to_s if page > 1
      stub_request(:get, url).with(query:).to_return_json(body: { repositories: [ { id: page } ] }, headers:)
    end
    org = github_installations(:one)
    stub_github_organization_membership(users(:one), org.account.login)

    assert_equal [ 1, 2, 3, 4 ], @client.repository_ids([ [ 100, 2 ] ])
    ids, memberships = @client.repositories_and_memberships([ [ 100, 2 ] ], [ org ], user_login: users(:one).login)
    assert_equal [ 1, 2, 3, 4 ], ids
    assert_equal "member", memberships.fetch(org.id)[:role]
    requests.each { |request| assert_requested request, times: 2 }
  end

  test "repository_ids fetches hinted pages in parallel and follows overflow pages" do
    stub_request(:get, "https://api.github.com/user/installations/100/repositories").with(query: { per_page: "100" }, headers: @headers)
      .to_return_json(
        body: { repositories: [ { id: 1 }, { id: 2 } ] },
        headers: { "Link" => '<https://api.github.com/user/installations/100/repositories?per_page=100&page=3>; rel="last"' }
      )
    stub_request(:get, "https://api.github.com/user/installations/100/repositories").with(query: { per_page: "100", page: "2" }, headers: @headers)
      .to_return_json(body: { repositories: [ { id: 2 }, { id: 3 } ] })
    stub_request(:get, "https://api.github.com/user/installations/100/repositories").with(query: { per_page: "100", page: "3" }, headers: @headers)
      .to_return_json(body: { repositories: [ { id: 4 } ] })
    stub_request(:get, "https://api.github.com/user/installations/200/repositories").with(query: { per_page: "100" }, headers: @headers)
      .to_return_json(body: { repositories: [ { id: 5 } ] })

    assert_equal [ 1, 2, 3, 5, 4 ].sort, @client.repository_ids([ [ 100, 2 ], [ 200, 1 ] ]).sort
  end

  test "repository_ids ignores empty speculative pages and denied installations" do
    stub_request(:get, "https://api.github.com/user/installations/100/repositories").with(query: { per_page: "100" }, headers: @headers)
      .to_return_json(body: { repositories: [ { id: 1 } ] })
    stub_request(:get, "https://api.github.com/user/installations/100/repositories").with(query: { per_page: "100", page: "2" }, headers: @headers)
      .to_return_json(body: { repositories: [] })
    stub_request(:get, "https://api.github.com/user/installations/200/repositories").with(query: { per_page: "100" }, headers: @headers)
      .to_return_json(body: { message: "Not Found" }, status: 404)

    assert_equal [ 1 ], @client.repository_ids([ [ 100, 2 ], [ 200, 1 ] ])
  end

  test "repository_ids propagates unauthorized and rate limit errors" do
    stub_request(:get, "https://api.github.com/user/installations/100/repositories").with(query: { per_page: "100" }, headers: @headers)
      .to_return_json(body: { message: "Bad credentials" }, status: 401)
    assert_raises(Octokit::Unauthorized) { @client.repository_ids([ [ 100, 1 ] ]) }

    stub_request(:get, "https://api.github.com/user/installations/100/repositories").with(query: { per_page: "100" }, headers: @headers)
      .to_return_json(body: { message: "API rate limit exceeded" }, status: 403, headers: { "X-RateLimit-Remaining" => "0" })
    assert_raises(Octokit::TooManyRequests) { @client.repository_ids([ [ 100, 1 ] ]) }
  end

  test "organization_memberships fetches multiple organizations in parallel" do
    first = github_installations(:one)
    second = github_installations(:two)
    stub_request(:get, "https://api.github.com/orgs/#{first.account.login}/memberships/octocat").with(headers: @headers)
      .to_return_json(body: { state: "active", role: "admin", organization: { id: first.account.github_id } })
    stub_request(:get, "https://api.github.com/orgs/#{second.account.login}/memberships/octocat").with(headers: @headers)
      .to_return_json(body: { message: "Forbidden" }, status: 403)

    result = @client.organization_memberships([ first, second ], "octocat")

    assert_equal({ state: "active", role: "admin", organization_id: first.account.github_id }, result[first.id])
    assert_nil result[second.id]
  end
end
