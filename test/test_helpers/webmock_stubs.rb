module WebMockStubs
  def stub_visible_repositories(user = users(:one), repositories: [ repositories(:one) ])
    user.github_installations.active.each do |installation|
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

  def stub_github_user_installations(user, installations:, app_id: nil)
    app_id ||= Rails.application.config.x.github_app.id
    stub_request(:get, "https://api.github.com/user/installations")
      .with(query: { per_page: 100 })
      .to_return_json(
        body: {
          total_count: installations.count,
          installations: installations.map do |installation|
            account = installation.account
            account_type = installation.account_type == "GitHubOrganization" ? "Organization" : "User"
            {
              id: installation.github_id,
              app_id:,
              account: {
                id: account.github_id,
                node_id: account.node_id,
                login: account.login,
                type: account_type,
                avatar_url: account.avatar_url
              },
              html_url: installation.html_url || (account_type == "User" ? "https://github.com/settings/installations/#{installation.github_id}" : "https://github.com/organizations/#{account.login}/settings/installations/#{installation.github_id}"),
              access_tokens_url: installation.default_access_tokens_url || "https://api.github.com/app/installations/#{installation.github_id}/access_tokens",
              suspended_at: installation.suspended_at,
              repository_selection: installation.repository_selection || "all",
              permissions: installation.permissions || {},
              created_at: installation.github_created_at || Time.current,
              updated_at: installation.github_updated_at || Time.current
            }
          end
        },
        status: 200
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

  def openai_response_body(text)
    { output: [ { type: "message", role: "assistant", content: [ { type: "output_text", text: } ] } ] }
  end
end
