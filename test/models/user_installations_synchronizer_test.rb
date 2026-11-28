require "test_helper"

class UserInstallationsSynchronizerTest < ActiveSupport::TestCase
  test "sync creates user_github_installations for existing installations" do
    user = users(:one)
    org1 = create(:github_organization, github_id: 200_000_001, login: "test-org-10000001")
    org2 = create(:github_organization, github_id: 200_000_002, login: "test-org-10000002")
    installation1 = create(:github_installation, github_id: 10_000_001, account: org1)
    installation2 = create(:github_installation, github_id: 10_000_002, account: org2)

    stub_github_user_installations(user, installations: [ installation1, installation2 ])
    stub_github_organization_membership(user, installation1.account.login, role: "member")
    stub_github_organization_membership(user, installation2.account.login, role: "member")

    assert_turbo_stream_broadcasts([ user, :installations ]) do
      assert_difference "UserGitHubInstallation.count", 1 do
        assert_event_reported("user_installation.created") do
          UserInstallationsSynchronizer.new(user).sync
        end
      end
    end

    assert user.user_github_installations.exists?(github_installation_id: installation1.id)
    assert user.user_github_installations.exists?(github_installation_id: installation2.id)
    user.reload
    assert user.installations_synced_at.present?
  end

  test "sync updates synced_at timestamp" do
    user = users(:one)
    org = create(:github_organization, github_id: 200_000_003, login: "test-org-10000003")
    installation = create(:github_installation, github_id: 10_000_003, account: org)
    user_installation = create(:user_github_installation, user:, github_installation: installation, synced_at: 2.hours.ago)

    stub_github_user_installations(user, installations: [ installation ])
    stub_github_organization_membership(user, installation.account.login, role: "member")

    assert_no_event_reported("user_installation.created") do
      UserInstallationsSynchronizer.new(user).sync
    end

    user_installation.reload
    assert user_installation.synced_at > 1.hour.ago
  end

  test "sync removes installations user no longer has access to" do
    user = users(:one)
    org1 = create(:github_organization, github_id: 200_000_004, login: "test-org-10000004")
    org2 = create(:github_organization, github_id: 200_000_005, login: "test-org-10000005")
    installation1 = create(:github_installation, github_id: 10_000_004, account: org1)
    installation2 = create(:github_installation, github_id: 10_000_005, account: org2)
    create(:user_github_installation, user:, github_installation: installation1)
    create(:user_github_installation, user:, github_installation: installation2)

    stub_github_user_installations(user, installations: [ installation1 ])
    stub_github_organization_membership(user, installation1.account.login, role: "member")

    assert_difference "UserGitHubInstallation.count", -2 do
      UserInstallationsSynchronizer.new(user).sync
    end

    assert user.user_github_installations.exists?(github_installation_id: installation1.id)
    assert_not user.user_github_installations.exists?(github_installation_id: installation2.id)
  end

  test "sync creates installations from API response" do
    user = users(:one)
    org1 = create(:github_organization, github_id: 200_000_006, login: "test-org-10000006")
    org2 = create(:github_organization, github_id: 200_000_007, login: "test-org-99999999")
    installation1 = create(:github_installation, github_id: 10_000_006, account: org1)
    installation2 = build(:github_installation, github_id: 99_999_999, account: org2)

    stub_github_user_installations(user, installations: [ installation1, installation2 ])
    stub_github_organization_membership(user, installation1.account.login, role: "member")
    stub_github_organization_membership(user, installation2.account.login, role: "member")

    assert_difference "GitHubInstallation.count", 1 do
    assert_difference "UserGitHubInstallation.count", 1 do
        UserInstallationsSynchronizer.new(user).sync
      end
    end

    assert user.user_github_installations.exists?(github_installation_id: installation1.id)
    new_installation = GitHubInstallation.find_by(github_id: 99_999_999)
    assert_not_nil new_installation
    assert user.user_github_installations.exists?(github_installation_id: new_installation.id)
  end

  test "sync filters out installations from other apps" do
    user = users(:one)
    org1 = create(:github_organization, github_id: 200_000_008, login: "test-org-10000007")
    org2 = create(:github_organization, github_id: 200_000_009, login: "test-org-99999998")
    installation1 = create(:github_installation, github_id: 10_000_007, account: org1)
    installation2 = create(:github_installation, github_id: 99_999_998, account: org2)
    other_app_id = 999_999_999

    stub_github_user_installations(
      user,
      installations: [ installation1, installation2 ],
      app_id: other_app_id
    )

    assert_turbo_stream_broadcasts([ user, :installations ]) do
      assert_no_difference "GitHubInstallation.count" do
        assert_difference "UserGitHubInstallation.count", -1 do
          UserInstallationsSynchronizer.new(user).sync
        end
      end
    end

    assert_not user.user_github_installations.exists?(github_installation_id: installation1.id)
    assert_not user.user_github_installations.exists?(github_installation_id: installation2.id)
    user.reload
    assert user.installations_synced_at.present?
  end

  test "sync only syncs Commitkin app installations" do
    user = users(:one)
    org = create(:github_organization, github_id: 200_000_008, login: "test-org-10000008")
    commitkin_installation = create(:github_installation, github_id: 10_000_008, account: org)
    other_app_id = 999_999_999

    stub_request(:get, "https://api.github.com/user/installations")
      .with(query: { per_page: 100 })
      .to_return_json(
        body: {
          total_count: 2,
          installations: [
            {
              id: 10_000_008,
              app_id: Rails.application.config.x.github_app.id,
              account: {
                id: 200_000_008,
                node_id: "O_kgDOAA0008",
                login: "test-org-10000008",
                type: "Organization",
                avatar_url: "https://avatars.githubusercontent.com/u/200000008?v=4"
              },
              html_url: "https://github.com/organizations/test-org-10000008/settings/installations/10000008",
              access_tokens_url: "https://api.github.com/app/installations/10000008/access_tokens",
              suspended_at: nil,
              repository_selection: "all",
              permissions: {},
              created_at: Time.current,
              updated_at: Time.current
            },
            {
              id: 99_999_997,
              app_id: other_app_id,
              account: {
                id: 200_999_997,
                node_id: "O_kgDOAA9997",
                login: "test-org-99999997",
                type: "Organization",
                avatar_url: "https://avatars.githubusercontent.com/u/200999997?v=4"
              },
              html_url: "https://github.com/organizations/test-org-99999997/settings/installations/99999997",
              access_tokens_url: "https://api.github.com/app/installations/99999997/access_tokens",
              suspended_at: nil,
              repository_selection: "all",
              permissions: {},
              created_at: Time.current,
              updated_at: Time.current
            }
          ]
        },
        status: 200
      )
    stub_github_organization_membership(user, "test-org-10000008", role: "member")

    assert_difference "UserGitHubInstallation.count", 0 do
      UserInstallationsSynchronizer.new(user).sync
    end

    assert user.user_github_installations.exists?(github_installation_id: commitkin_installation.id)
    other_installation = GitHubInstallation.find_by(github_id: 99_999_997)
    assert_nil other_installation
  end

  test "sync stores admin role for organization admin" do
    user = users(:one)
    org = create(:github_organization, github_id: 200_000_009, login: "test-org-10000009")
    installation = create(:github_installation, github_id: 10_000_009, account: org)

    stub_github_user_installations(user, installations: [ installation ])
    stub_github_organization_membership(user, installation.account.login, role: "admin")

    UserInstallationsSynchronizer.new(user).sync

    user_installation = user.user_github_installations.find_by(github_installation_id: installation.id)
    assert_not_nil user_installation
    assert_equal "admin", user_installation.role
    assert user_installation.admin?
  end

  test "sync stores member role for organization member" do
    user = users(:one)
    org = create(:github_organization, github_id: 200_000_010, login: "test-org-10000010")
    installation = create(:github_installation, github_id: 10_000_010, account: org)

    stub_github_user_installations(user, installations: [ installation ])
    stub_github_organization_membership(user, installation.account.login, role: "member")

    UserInstallationsSynchronizer.new(user).sync

    user_installation = user.user_github_installations.find_by(github_installation_id: installation.id)
    assert_not_nil user_installation
    assert_equal "member", user_installation.role
    assert_not user_installation.admin?
  end

  test "sync stores admin role for user installation" do
    user = users(:one)
    installation = create(:github_installation, github_id: 10_000_011, account: user.github_user)

    stub_github_user_installations(user, installations: [ installation ])

    UserInstallationsSynchronizer.new(user).sync

    user_installation = user.user_github_installations.find_by(github_installation_id: installation.id)
    assert_not_nil user_installation
    assert_equal "admin", user_installation.role
    assert user_installation.admin?
  end

  test "sync handles organization membership API errors gracefully" do
    user = users(:one)
    org = create(:github_organization, github_id: 200_000_012, login: "test-org-10000012")
    installation = create(:github_installation, github_id: 10_000_012, account: org)

    stub_github_user_installations(user, installations: [ installation ])
    stub_github_organization_membership_not_found(user, installation.account.login)

    UserInstallationsSynchronizer.new(user).sync

    user_installation = user.user_github_installations.find_by(github_installation_id: installation.id)
    assert_not_nil user_installation
    assert_nil user_installation.role
  end

  test "sync does not store role for pending organization membership" do
    user = users(:one)
    org = create(:github_organization, github_id: 200_000_013, login: "test-org-10000013")
    installation = create(:github_installation, github_id: 10_000_013, account: org)

    stub_github_user_installations(user, installations: [ installation ])
    stub_request(:get, "https://api.github.com/orgs/#{installation.account.login}/memberships/#{user.github_user.login}")
      .to_return_json(
        body: {
          role: "member",
          state: "pending"
        },
        status: 200
      )

    UserInstallationsSynchronizer.new(user).sync

    user_installation = user.user_github_installations.find_by(github_installation_id: installation.id)
    assert_not_nil user_installation
    assert_nil user_installation.role
  end

  test "sync refreshes the installation repository inventory" do
    user = users(:one)
    org = github_organizations(:test_org)
    installation = create(:github_installation, github_id: 10_000_014, account: org)

    stub_github_user_installations(user, installations: [ installation ])
    stub_github_organization_membership(user, installation.account.login, role: "member")

    assert_enqueued_with(job: RepositorySyncJob, args: [ installation ]) do
      UserInstallationsSynchronizer.new(user).sync
    end
  end


  test "sync skips user when token refresh fails" do
    user = users(:one)
    org = create(:github_organization, github_id: 200_000_016, login: "test-org-10000016")
    installation = create(:github_installation, github_id: 10_000_016, account: org)
    create(:user_github_installation, user:, github_installation: installation)
    user.update!(github_access_token: "gho_expired", github_refresh_token: "ghr_bad", github_token_expires_at: 1.hour.ago, installations_synced_at: 2.hours.ago)
    synced_at = user.installations_synced_at

    stub_github_token_refresh_failure

    assert_no_difference "UserGitHubInstallation.count" do
      UserInstallationsSynchronizer.new(user).sync
    end

    user.reload
    assert_equal synced_at, user.installations_synced_at
    assert_nil user.github_access_token
  end

  test "sync refreshes expired token before syncing installations" do
    user = users(:one)
    org = create(:github_organization, github_id: 200_000_017, login: "test-org-10000017")
    installation = create(:github_installation, github_id: 10_000_017, account: org)

    user.update!(github_access_token: "gho_expired", github_refresh_token: "ghr_test", github_token_expires_at: 1.hour.ago)
    stub_github_token_refresh(refresh_token: "ghr_test", access_token: "gho_refreshed", new_refresh_token: "ghr_new")
    stub_github_user_installations(user, installations: [ installation ])
    stub_github_organization_membership(user, installation.account.login, role: "member")

    UserInstallationsSynchronizer.new(user).sync

    user.reload
    assert_equal "gho_refreshed", user.github_access_token
    assert_equal "ghr_new", user.github_refresh_token
    assert user.installations_synced_at.present?
  end
end
