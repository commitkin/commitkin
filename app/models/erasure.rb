class Erasure < ApplicationRecord
  class Pending < StandardError; end
  class RemotePending < StandardError; end

  encrypts :grant_token
  self.filter_attributes += [ :grant_token ]

  scope :unfinished, -> { where(completed_at: nil) }

  def self.key(kind, number)
    OpenSSL::HMAC.hexdigest("SHA256", Rails.application.key_generator.generate_key("commitkin erasures"), "#{kind}/#{number}")
  end

  # Serialize sign-ins, installation imports and erasures even when no local account exists yet.
  def self.with_owner(number, *other_owners)
    transaction do
      connection_pool.with_connection do |db|
        [ number, *other_owners ].uniq.sort.each do |owner|
          lock_id = Integer(key(:owner, owner).first(15), 16)
          db.execute("SELECT pg_advisory_xact_lock(#{lock_id})")
        end
      end
      yield
    end
  end

  def self.for_person(user, target:)
    api = GitHub::API::BearerTokenRESTClient.new
    remote = begin
      api.find_user_installation(user.login)
    rescue Octokit::NotFound
      nil
    end
    if remote && (remote.account.id != user.github_id || remote.account.type != "User")
      raise User::Access::Denied
    end
    local = GitHubAccount.find_by(github_id: user.github_id)&.installation
    if remote && local&.github_id != remote.id
      GitHubInstallation.upsert_from_payload!(remote.to_attrs)&.sync_repositories
      return
    end
    raise User::Access::Denied unless target == local
    remove!(owner_id: user.github_id, installation_number: local&.github_id, user:)
  end

  def self.remove!(owner_id:, installation_number:, user: nil, remote_removed: false)
    with_owner(owner_id) do
      owner_key = key(:owner, owner_id)
      installation_key = key(:installation, installation_number) if installation_number
      prior = find_by(installation_key:) if installation_key
      # The user may delete their profile after an uninstall or while its webhook is being processed.
      return prior if prior && !user
      account = GitHubAccount.lock.find_by(github_id: owner_id)
      installation = account&.installation
      raise Pending if installation && installation.github_id != installation_number
      user&.lock!
      record = unfinished.lock.find_by(owner_key:) || new(owner_key:)
      if installation_number && (!prior || prior == record)
        record.installation_key = installation_key
        record.installation_number = installation_number unless remote_removed
      end
      record.account_record_id ||= account&.id
      if user
        record.assign_attributes(user_record_id: user.id, grant_token: user.github_access_token)
        browser_ids = user.analytics_consents.order(:id).lock.pluck(:id)
        record.analytics_ids = [ user.id, *browser_ids ] if browser_ids.any?
      end
      record.save!
      record.erase_local!(account, user)
      WebhookDelivery.forget_subject!(owner_id, installation_number, personal: user.present?)
      ErasureJob.perform_later(record)
      record
    end
  end

  def erase_local!(account, user)
    if account
      account.lock!
      Enrollment.where(producer_account: account).or(Enrollment.where(consumer_account: account)).destroy_all
      GitHubInstallation::TOKENS.delete(account.installation.github_id) if account.installation
      account.destroy!
    end
    User::Access.erase_cached_access!(user_record_id) if user_record_id
    user&.destroy!
    User::Access.expire_all
  end

  def finish!
    with_lock do
      if grant_token
        update!(grant_token: nil) if GitHub::API::OAuthClient.new.delete_app_authorization(grant_token)
      end
    end
    with_lock do
      return if completed_at?
      if installation_number
        client = GitHub::API::BearerTokenRESTClient.new
        begin
          remote = client.installation(installation_number)
          raise "Installation owner changed" unless self.class.key(:owner, remote.account.id) == owner_key
          client.delete_installation(installation_number)
          client.installation(installation_number)
          raise RemotePending
        rescue Octokit::NotFound
          update!(installation_number: nil)
        end
      end
      if analytics_ids.present?
        AnalyticsConsent.client.delete_people(analytics_ids) if Rails.env.production? || Rails.configuration.x.posthog_project_token.present?
        update!(analytics_ids: nil)
      end
      unless grant_token?
        Journal.record!(self)
        update!(completed_at: Time.current)
      end
    end
    raise RemotePending unless completed_at?
  end
end

# == Schema Information
#
# Table name: erasures
# Database name: primary
#
#  id                  :uuid             not null, primary key
#  analytics_ids       :uuid             is an Array
#  completed_at        :datetime
#  grant_token         :text
#  installation_key    :string
#  installation_number :bigint
#  owner_key           :string           not null
#  created_at          :datetime         not null
#  updated_at          :datetime         not null
#  account_record_id   :uuid
#  user_record_id      :uuid
#
# Indexes
#
#  index_erasures_on_installation_key  (installation_key) UNIQUE
#  index_erasures_on_owner_key         (owner_key) UNIQUE WHERE (completed_at IS NULL)
#
