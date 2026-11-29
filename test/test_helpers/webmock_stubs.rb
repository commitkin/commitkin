module WebMockStubs
  # Stubs what the user's GitHub token can see: the installations holding these repositories
  # (plus any extra ones) and, within each, these repositories.
  def stub_github_access(user = users(:one), repositories: [ repositories(:one) ], installations: [])
    installations = (repositories.map(&:github_installation) + installations).uniq
    stub_request(:get, "https://api.github.com/user/installations")
      .with(query: { per_page: "100" }, headers: { "Authorization" => "token #{user.github_access_token}" })
      .to_return_json(body: { total_count: installations.size, installations: installations.map { { id: it.github_id, app_id: Rails.configuration.x.github_app.id } } })
    installations.each do |installation|
      ids = repositories.select { |repo| repo.github_installation_id == installation.id }
      stub_request(:get, "https://api.github.com/user/installations/#{installation.github_id}/repositories")
        .with(query: { per_page: "100" }, headers: { "Authorization" => "token #{user.github_access_token}" })
        .to_return_json(body: { repositories: ids.map { |repo| { id: repo.github_id } } })
    end
  end

  def stub_github_installation_token(installation)
    stub_request(:post, "https://api.github.com/app/installations/#{installation.github_id}/access_tokens")
      .to_return_json(body: { token: "test-token" }, status: 200)
  end

  def stub_github_installation_lookup(installation_id, account:)
    stub_request(:get, "https://api.github.com/app/installations/#{installation_id}")
      .to_return_json(
        body: {
          id: installation_id,
          account: {
            id: account.github_id,
            node_id: account.node_id,
            login: account.login,
            type: account.class.name == "GitHubOrganization" ? "Organization" : "User",
            avatar_url: account.avatar_url
          },
          html_url: "https://github.com/organizations/#{account.login}/settings/installations/#{installation_id}",
          suspended_at: nil,
          access_tokens_url: "https://api.github.com/app/installations/#{installation_id}/access_tokens",
          repository_selection: "all",
          permissions: {},
          created_at: Time.current.iso8601,
          updated_at: Time.current.iso8601
        },
        status: 200
      )
  end

  def stub_github_token_refresh(refresh_token:, access_token:, new_refresh_token: nil, expires_in: 28_800)
    stub_request(:post, "https://github.com/login/oauth/access_token")
      .to_return_json(
        body: {
          access_token: access_token,
          refresh_token: new_refresh_token || refresh_token,
          expires_in: expires_in
        },
        status: 200
      )
  end

  def stub_github_token_refresh_failure(error: "bad_refresh_token")
    stub_request(:post, "https://github.com/login/oauth/access_token")
      .to_return_json(body: { error: error }, status: 200)
  end

  def stub_github_user(user, token: nil, scopes: "user:email, read:org")
    token ||= user.github_access_token
    scopes = scopes.join(", ") if scopes.is_a?(Array)

    stub_request(:get, "https://api.github.com/user")
      .with(headers: { "Authorization" => "token #{token}" })
      .to_return_json(
        body: {
          id: user.github_user.github_id,
          node_id: user.github_user.node_id,
          login: user.github_user.login,
          name: user.name,
          email: user.email
        },
        status: 200,
        headers: { "X-OAuth-Scopes" => scopes }
      )
  end

  def stub_github_organization_membership(user, organization_login, role: "member")
    stub_request(:get, "https://api.github.com/orgs/#{organization_login}/memberships/#{user.github_user.login}")
      .to_return_json(
        body: {
          role: role.to_s,
          state: "active"
        },
        status: 200
      )
  end

  def stub_github_organization_membership_not_found(user, organization_login)
    stub_request(:get, "https://api.github.com/orgs/#{organization_login}/memberships/#{user.github_user.login}")
      .to_return_json(body: { message: "Not Found" }, status: 404)
  end
end
