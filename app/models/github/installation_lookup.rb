module GitHub
  class InstallationLookup
    def initialize(installation_id)
      @installation_id = installation_id
    end

    def upsert(installation_payload)
      result = GitHubInstallation.upsert_from_webhook!(installation_payload)
      return result if result.present?

      lookup_and_upsert(installation_payload)
    end

    private

    def lookup_and_upsert(original_payload)
      app_client = GitHub::API::BearerTokenRESTClient.new
      installation_data = app_client.installation(@installation_id)

      full_payload = original_payload.merge(
        account: {
          id: installation_data.account.id,
          node_id: installation_data.account.node_id,
          login: installation_data.account.login,
          type: installation_data.account.type,
          avatar_url: installation_data.account.avatar_url
        },
        html_url: installation_data.html_url,
        suspended_at: installation_data.suspended_at,
        access_tokens_url: installation_data.access_tokens_url,
        repository_selection: installation_data.repository_selection,
        permissions: installation_data.permissions.to_h,
        created_at: installation_data.created_at,
        updated_at: installation_data.updated_at
      )
      GitHubInstallation.upsert_from_webhook!(full_payload)
    rescue Octokit::NotFound
      nil
    end
  end
end
