require "test_helper"

class User::AccessTest < ActiveSupport::TestCase
  setup do
    @user = users(:one)
    @installation = github_installations(:one)
    @repository = repositories(:one)
  end

  test "repositories are the active ones GitHub reports in active installations" do
    archived = create(:repository, github_installation: @installation, archived: true)
    suspended = github_installations(:two)
    stub_github_access(@user, repositories: [ @repository, archived, repositories(:two) ], installations: [ suspended ])

    assert_equal [ @repository ], @user.access.repositories.to_a
    assert_equal [ @installation, suspended ].sort_by(&:id), @user.access.installations.sort_by(&:id)
  end

  test "installations of other GitHub Apps are ignored" do
    stub_request(:get, "https://api.github.com/user/installations").with(query: { per_page: "100" })
      .to_return_json(body: { installations: [ { id: @installation.github_id, app_id: 999 } ] })

    assert_empty @user.access.installations
    assert_empty @user.access.repositories
  end

  test "an installation GitHub no longer lets the user read contributes no repositories" do
    stub_github_access(@user)
    stub_request(:get, "https://api.github.com/user/installations/#{@installation.github_id}/repositories")
      .with(query: { per_page: "100" }).to_return_json(body: { message: "Not Found" }, status: 404)

    assert_empty @user.access.repositories
  end

  test "reads are cached per user until a webhook expires them" do
    with_memory_cache do
      stub_github_access(@user)
      2.times { assert_equal [ @repository ], User::Access.new(@user).repositories.to_a }
      assert_requested :get, "https://api.github.com/user/installations?per_page=100", times: 1

      User::Access.expire_all
      User::Access.new(@user).repositories.to_a
      assert_requested :get, "https://api.github.com/user/installations?per_page=100", times: 2
    end
  end

  test "stale membership reads enqueue one refresh including suspended organizations but only active repositories" do
    with_memory_cache do
      suspended = github_installations(:two)
      stub_github_organization_membership(@user, suspended.account.login, role: "admin")
      assert @user.access.organization_owner?(suspended)

      travel User::Access::TTL + 1.second do
        stub_github_organization_membership(@user, suspended.account.login, role: "member")
        assert_enqueued_jobs 1, only: UserAccessRefreshJob do
          2.times { assert User::Access.new(@user).organization_owner?(suspended) }
        end
        assert_requested :get, "https://api.github.com/orgs/#{suspended.account.login}/memberships/#{@user.login}", times: 1

        stub_github_access(@user, installations: [ suspended ])
        stub_github_organization_membership(@user, @installation.account.login, role: "admin")
        perform_enqueued_jobs only: UserAccessRefreshJob

        assert_not User::Access.new(@user).organization_owner?(suspended)
        assert_not_requested :get, "https://api.github.com/user/installations/#{suspended.github_id}/repositories?per_page=100"
        assert_equal [ @repository ], User::Access.new(@user).repositories.to_a
        assert User::Access.new(@user).administrator?(@installation)
        assert_requested :get, "https://api.github.com/orgs/#{@installation.account.login}/memberships/#{@user.login}", times: 1
      end
    end
  end

  test "installation and repository access refetch synchronously after TTL" do
    with_memory_cache do
      stub_github_access(@user)
      assert_equal [ @repository ], User::Access.new(@user).repositories.to_a

      travel User::Access::TTL + 1.second do
        stub_github_access(@user, repositories: [])
        assert_no_enqueued_jobs only: UserAccessRefreshJob do
          access = User::Access.new(@user)
          assert_empty access.installations
          assert_empty access.repositories
        end
      end
    end
  end

  test "membership reads past STALE_TTL refetch synchronously from GitHub" do
    with_memory_cache do
      stub_github_organization_membership(@user, @installation.account.login, role: "admin")
      assert @user.access.organization_owner?(@installation)

      travel User::Access::STALE_TTL + 1.second do
        stub_github_organization_membership(@user, @installation.account.login, role: "member")
        assert_no_enqueued_jobs only: UserAccessRefreshJob do
          assert_not User::Access.new(@user).organization_owner?(@installation)
        end
      end
    end
  end

  test "an expired token refreshes before computing cache keys so installations stay cached" do
    with_memory_cache do
      @user.update!(github_access_token: "gho_expired", github_refresh_token: "ghr_test", github_token_expires_at: 1.hour.ago)
      stub_github_token_refresh(refresh_token: "ghr_test", access_token: "gho_refreshed", new_refresh_token: "ghr_new")
      stub_request(:get, "https://api.github.com/user/installations")
        .with(query: { per_page: "100" }, headers: { "Authorization" => "token gho_refreshed" })
        .to_return_json(body: { total_count: 1, installations: [ { id: @installation.github_id, app_id: Rails.configuration.x.github_app.id } ] })
      stub_request(:get, "https://api.github.com/user/installations/#{@installation.github_id}/repositories")
        .with(query: { per_page: "100" }, headers: { "Authorization" => "token gho_refreshed" })
        .to_return_json(body: { repositories: [ { id: @repository.github_id } ] })

      assert_equal [ @repository ], User::Access.new(@user).repositories.to_a
      assert_equal [ @repository ], User::Access.new(@user.reload).repositories.to_a

      assert_requested :get, "https://api.github.com/user/installations?per_page=100", times: 1
    end
  end

  test "administrator? and organization_owner? share one cached membership lookup" do
    with_memory_cache do
      stub_github_access(@user)
      stub_github_organization_membership(@user, @installation.account.login, role: "admin")

      assert User::Access.new(@user).administrator?(@installation)
      assert User::Access.new(@user).organization_owner?(@installation)
      assert_requested :get, "https://api.github.com/orgs/#{@installation.account.login}/memberships/#{@user.login}", times: 1

      assert User::Access.new(@user).organization_owner?(@installation, fresh: true)
      assert_requested :get, "https://api.github.com/orgs/#{@installation.account.login}/memberships/#{@user.login}", times: 2
    end
  end

  test "fresh access rechecks GitHub even when the user already loaded repositories" do
    with_memory_cache do
      stub_github_access(@user)
      assert_equal [ @repository ], @user.access.repositories.to_a

      stub_github_access(@user, repositories: [])
      assert_empty @user.access(fresh: true).repositories
    end
  end

  test "a new GitHub token does not reuse another token's cached access" do
    with_memory_cache do
      stub_github_access(@user)
      User::Access.new(@user).repositories.to_a
      @user.update!(github_access_token: "gho_rotated")
      stub_github_access(@user)

      User::Access.new(@user).repositories.to_a

      assert_requested :get, "https://api.github.com/user/installations?per_page=100", headers: { "Authorization" => "token gho_rotated" }
    end
  end

  test "organization admins are active members with the admin role" do
    stub_github_access(@user)
    stub_github_organization_membership(@user, @installation.account.login, role: "admin")
    assert @user.access.administrator?(@installation)

    stub_github_organization_membership(@user, @installation.account.login, role: "member")
    assert_not User::Access.new(@user).administrator?(@installation)
  end

  test "a personal installation is administered only by its owner" do
    personal = personal_installation(@user)
    other = create(:github_installation, account: create(:github_account, :user))
    stub_github_access(@user, repositories: [], installations: [ personal, other ])

    assert @user.access.administrator?(personal)
    assert_not @user.access.administrator?(other)
  end

  test "suspended or unreported installations are never administered" do
    stub_github_access(@user)

    assert_not @user.access.administrator?(github_installations(:two))
  end

  test "require_admin! rechecks membership even when a stale answer is cached" do
    with_memory_cache do
      stub_github_access(@user)
      stub_github_organization_membership(@user, @installation.account.login, role: "admin")
      assert @user.access.administrator?(@installation)

      stub_github_organization_membership(@user, @installation.account.login, role: "member")
      assert User::Access.new(@user).administrator?(@installation), "reads use the cached answer"
      assert_raises(User::Access::Denied) { User::Access.new(@user).require_admin!(@installation) }
    end
  end

  test "a rejected token is forgotten and reported as expired" do
    stub_request(:get, "https://api.github.com/user/installations").with(query: { per_page: "100" })
      .to_return_json(body: { message: "Bad credentials" }, status: 401)

    assert_raises(User::Access::Expired) { @user.access.repositories.to_a }
    assert_nil @user.reload.github_access_token
  end

  test "a user without a usable token is reported as expired" do
    @user.update!(github_access_token: nil)

    assert_raises(User::Access::Expired) { @user.access.installations.to_a }
  end

  test "rate limiting is not mistaken for missing access" do
    stub_github_access(@user)
    stub_request(:get, "https://api.github.com/user/installations/#{@installation.github_id}/repositories")
      .with(query: { per_page: "100" }).to_return_json(body: { message: "API rate limit exceeded" }, status: 403, headers: { "X-RateLimit-Remaining" => "0" })

    assert_raises(Octokit::TooManyRequests) { @user.access.repositories.to_a }
  end

  test "priming grants a tokenless demo user access without calling GitHub" do
    with_memory_cache do
      @user.update!(github_access_token: nil)
      @user.access.prime(installations: [ @installation ], repositories: [ @repository ])

      access = User::Access.new(@user)
      assert_equal [ @repository ], access.repositories.to_a
      assert access.administrator?(@installation)
    end
  end

  test "developer login grants only seeded installations and repositories" do
    @user.update!(github_id: User::DEMO_GITHUB_ID, login: "demo", github_access_token: nil)
    @installation.update!(github_id: 9_200_001)
    @repository.update!(github_id: 9_300_001)
    create(:repository, github_installation: @installation)

    with_memory_cache do
      user = User.from_developer_login("demo")

      assert_equal @user, user
      assert_equal [ @installation ], user.access.installations.to_a
      assert_equal [ @repository ], user.access.repositories.to_a
    end
  end

  test "developer login requires the tokenless seeded account and its exact login" do
    assert_nil User.from_developer_login("demo")
    @user.update!(github_id: User::DEMO_GITHUB_ID, login: "demo")
    assert_nil User.from_developer_login("demo")
    @user.update!(github_access_token: nil)
    assert_nil User.from_developer_login(users(:two).login)
  end

  test "developer login selects the demo user when the former seed ID belongs to a GitHub user" do
    real_user = users(:two)
    real_user.update!(github_id: 14_007)
    @user.update!(github_id: User::DEMO_GITHUB_ID, login: "demo", github_access_token: nil)

    assert_equal @user, User.from_developer_login("demo")
    assert_nil User.from_developer_login(real_user.login)
  end
end
