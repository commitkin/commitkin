# What a signed-in user can see and administer, read live from GitHub with the user's own token.
# Installation and repository permissions expire after TTL even without a webhook. Memberships
# for display can be served until STALE_TTL while refreshing. Writes recheck admin rights live.
class User::Access
  class Denied < StandardError; end
  class Expired < StandardError; end

  TTL = 2.minutes
  STALE_TTL = 30.minutes
  REFRESH_LOCK_TTL = 30.seconds
  GENERATION_KEY = "github-access/generation"

  def self.expire_all
    Rails.cache.increment(GENERATION_KEY)
  end

  def self.erase_cached_access!(user_id)
    case Rails.cache
    when SolidCache::Store
      # Solid Cache stores expanded keys as bytea, including the UUID of the local profile.
      SolidCache::Entry.where("position(convert_to(?, 'UTF8') in key) > 0", "/#{user_id}/").in_batches.delete_all
    when ActiveSupport::Cache::MemoryStore, ActiveSupport::Cache::FileStore
      Rails.cache.delete_matched(%r{github-access/[^/]+/#{Regexp.escape(user_id)}/})
    end
  end

  def initialize(user, fresh: false)
    @fresh = fresh
    @user = user
    @memberships = {}
  end

  def installations
    @installations ||= GitHubInstallation.where(github_id: installation_ids)
  end

  def repositories
    @repositories ||= Repository.active
      .where(github_installation: installations.active, github_id: repository_ids)
  end

  def administered_installations
    active = installations.active.includes(:account).to_a
    prefetch_memberships(active.select { it.account.organization? })
    active.select { |installation| administrator?(installation) }
  end

  def administrator?(installation, fresh: false)
    return false if installation.suspended? || installations.exclude?(installation)
    return installation.account.github_id == @user.github_id if installation.account.user?

    membership = organization_membership(installation, fresh:)
    membership.present? && membership[:state] == "active" && membership[:role] == "admin"
  end

  def organization_owner?(installation, fresh: false)
    membership = organization_membership(installation, fresh:)
    membership.present? && membership[:state] == "active" && membership[:role] == "admin" &&
      membership[:organization_id] == installation.account.github_id
  end

  def require_admin!(installation)
    raise Denied unless administrator?(installation, fresh: true)
  end

  def refresh_cached_access
    reported = installations.includes(:account).to_a
    hints = repository_page_hints(reported.select(&:active?))
    org_installations = reported.select { it.account.organization? }

    repo_ids, memberships = with_token_handling do
      client.repositories_and_memberships(hints, org_installations, user_login: @user.login)
    end
    write_cache(:repositories, value: repo_ids)
    memberships.each do |installation_id, membership|
      @memberships[installation_id] = membership
      write_cache(:membership, installation_id, value: membership)
    end
  end

  # These IDs belong to the fictional installations and repositories in db/seeds.rb. Keep them in sync.
  def prime_demo
    installations = GitHubInstallation.where(github_id: [ 9_200_001, 9_200_002 ])
    repositories = Repository.where(github_installation: installations, github_id: [ 9_300_001, 9_300_002, 9_300_003, 9_300_004, 9_300_010 ])
    prime(installations:, repositories:)
  end

  def prime(installations:, repositories:, administered: installations, expires_in: 12.hours)
    write_cache(:installations, value: installations.map(&:github_id), fresh_in: expires_in, expires_in:)
    write_cache(:repositories, value: repositories.map(&:github_id), fresh_in: expires_in, expires_in:)
    administered.each do |installation|
      next unless installation.account.organization?

      membership = { state: "active", role: "admin", organization_id: installation.account.github_id }
      write_cache(:membership, installation.id, value: membership, fresh_in: expires_in, expires_in:)
    end
  end

  private

  def installation_ids
    cached(:installations, fresh: @fresh) do
      client.installation_ids(app_id: Rails.configuration.x.github_app.id)
    end
  end

  def repository_ids
    cached(:repositories, fresh: @fresh) do
      active = installations.active.to_a
      client.repository_ids(repository_page_hints(active))
    end
  end

  def organization_membership(installation, fresh: false)
    return @memberships[installation.id] if !fresh && @memberships.key?(installation.id)

    @memberships[installation.id] = cached(:membership, installation.id, fresh:, allow_stale: true) do
      client.organization_membership(installation.account.login, @user.login)
    end
  end

  def prefetch_memberships(org_installations)
    return if org_installations.size <= 1

    ensure_fresh_token
    uncached = if @fresh
      org_installations
    else
      org_installations.reject do |installation|
        @memberships.key?(installation.id) || cached_entry?(cache_key(:membership, installation.id))
      end
    end
    return if uncached.empty?

    memberships = with_token_handling { client.organization_memberships(uncached, @user.login) }
    memberships.each do |installation_id, membership|
      @memberships[installation_id] = membership
      write_cache(:membership, installation_id, value: membership)
    end
  end

  def repository_page_hints(active_installations)
    return [] if active_installations.empty?

    counts = Repository.active.where(github_installation: active_installations).group(:github_installation_id).count
    active_installations.map do |installation|
      expected_pages = [ (counts.fetch(installation.id, 0) / GitHub::API::UserAccessClient::PAGE_SIZE.to_f).ceil, 1 ].max
      [ installation.github_id, expected_pages ]
    end
  end

  def cached(*key, fresh: false, allow_stale: false, &)
    ensure_fresh_token
    entry = Rails.cache.read(cache_key(*key)) unless fresh
    if valid_cache_entry?(entry)
      return entry[:value] if Time.current.to_f < entry[:fresh_until]

      if allow_stale
        schedule_refresh
        return entry[:value]
      end
    end

    value = with_token_handling(&)
    write_cache(*key, value:)
    value
  end

  def with_token_handling
    yield
  rescue Octokit::Unauthorized
    @user.forget_github_tokens!
    raise Expired
  end

  def write_cache(*key, value:, fresh_in: TTL, expires_in: STALE_TTL)
    Rails.cache.write(cache_key(*key), { value:, fresh_until: Time.current.to_f + fresh_in.to_f }, expires_in:)
  end

  def valid_cache_entry?(entry)
    entry.is_a?(Hash) && entry.key?(:value) && entry.key?(:fresh_until)
  end

  def cached_entry?(full_key)
    valid_cache_entry?(Rails.cache.read(full_key))
  end

  def schedule_refresh
    return if @user.github_access_token.blank?
    return unless Rails.cache.write(cache_key(:refresh_lock), true, unless_exist: true, expires_in: REFRESH_LOCK_TTL)

    UserAccessRefreshJob.perform_later(@user)
  end

  def ensure_fresh_token
    return if @token_checked

    @user.refresh_github_token_if_needed
    @token_checked = true
  end

  def client
    ensure_fresh_token
    raise Expired if @user.github_access_token.blank?

    @client ||= GitHub::API::UserAccessClient.new(@user.github_access_token)
  end

  def cache_key(*key)
    [ "github-access", generation, @user.id, token_digest, *key ]
  end

  def token_digest
    Digest::SHA256.hexdigest(@user.github_access_token.to_s).first(16)
  end

  def generation
    @generation ||= Rails.cache.read(GENERATION_KEY).to_i
  end
end
