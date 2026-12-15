# What a signed-in user can see and administer, read live from GitHub with the user's own token.
# Reads are cached briefly. Installation and repository webhooks call expire_all so changes show
# up at once, and writes confirm admin rights with a fresh call.
class User::Access
  class Denied < StandardError; end
  class Expired < StandardError; end

  TTL = 2.minutes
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
  end

  def installations
    @installations ||= GitHubInstallation.where(github_id: installation_ids)
  end

  def repositories
    @repositories ||= Repository.active
      .where(github_installation: installations.active, github_id: repository_ids)
  end

  def administered_installations
    installations.active.includes(:account).select { |installation| administrator?(installation) }
  end

  def administrator?(installation, fresh: false)
    return false if installation.suspended? || installations.exclude?(installation)
    return installation.account.github_id == @user.github_id if installation.account.user?

    cached(:admin, installation.id, fresh:) do
      membership = GitHub::API.unless_denied { client.organization_membership(installation.account.login, user: @user.login) }
      membership&.state == "active" && membership.role == "admin"
    end
  end

  def organization_owner?(installation, fresh: false)
    account = installation.account
    cached(:uninstall, installation.id, fresh:) do
      membership = GitHub::API.unless_denied { client.organization_membership(account.login, user: @user.login) }
      membership&.state == "active" && membership.role == "admin" && membership.organization&.id == account.github_id
    end
  end

  def require_admin!(installation)
    raise Denied unless administrator?(installation, fresh: true)
  end

  # These IDs belong to the fictional installations and repositories in db/seeds.rb. Keep them in sync.
  def prime_demo
    installations = GitHubInstallation.where(github_id: [ 9_200_001, 9_200_002 ])
    repositories = Repository.where(github_installation: installations, github_id: [ 9_300_001, 9_300_002, 9_300_003, 9_300_004, 9_300_010 ])
    prime(installations:, repositories:)
  end

  def prime(installations:, repositories:, administered: installations, expires_in: 12.hours)
    Rails.cache.write(cache_key(:installations), installations.map(&:github_id), expires_in:)
    Rails.cache.write(cache_key(:repositories), repositories.map(&:github_id), expires_in:)
    administered.each do |installation|
      Rails.cache.write(cache_key(:admin, installation.id), true, expires_in:)
      Rails.cache.write(cache_key(:uninstall, installation.id), true, expires_in:) if installation.account.organization?
    end
  end

  private

  def installation_ids
    cached(:installations, fresh: @fresh) do
      app_id = Rails.configuration.x.github_app.id
      client.find_user_installations.installations.select { |installation| installation.app_id == app_id }.map(&:id)
    end
  end

  def repository_ids
    cached(:repositories, fresh: @fresh) do
      installations.active.flat_map do |installation|
        GitHub::API.unless_denied([]) { client.find_installation_repositories_for_user(installation.github_id).repositories.map(&:id) }
      end
    end
  end

  def cached(*key, fresh: false, &)
    Rails.cache.fetch(cache_key(*key), expires_in: TTL, force: fresh, &)
  rescue Octokit::Unauthorized
    @user.forget_github_tokens!
    raise Expired
  end

  def client
    raise Expired unless @user.github_token_usable?

    @client ||= @user.github_client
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
