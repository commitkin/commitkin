class WebhookDelivery < ApplicationRecord
  EVENTS = %w[installation installation_repositories installation_target repository push pull_request issue_comment workflow_run github_app_authorization]

  enum :event, EVENTS.index_by(&:itself), validate: true

  validates :delivery_id, presence: true

  # GitHub redelivers with the same delivery id, so only the first copy is stored and processed.
  def self.receive!(delivery_id:, event:, action:, payload:)
    data = minimal_payload(event, payload)
    number = data.dig("installation", "id")
    forgotten = number && Erasure.exists?(installation_key: Erasure.key(:installation, number))
    inserted = insert({ delivery_id:, event:, action:, payload: forgotten ? {} : data,
      processed_at: forgotten ? Time.current : nil }, unique_by: :delivery_id, returning: :id)
    return if inserted.empty? || forgotten

    find(inserted.first.fetch("id")).tap { GitHub::WebhookJob.perform_later(it) }
  end

  def self.minimal_payload(event, payload)
    data = payload.stringify_keys
    result = data.slice("action")
    keep = ->(key, fields) { result[key] = data[key].slice(*fields) if data[key].is_a?(Hash) }
    keep.call("installation", %w[id])
    case event
    when "installation"
      installation = data["installation"]
      if installation && installation["account"]
        fields = %w[created new_permissions_accepted suspend unsuspend].include?(data["action"]) ? %w[id type login] : %w[id]
        result["installation"]["account"] = installation["account"].slice(*fields)
        result["installation"].merge!(installation.slice("suspended_at"))
      end
    when "installation_target"
      keep.call("account", %w[id login])
    when "github_app_authorization"
      keep.call("sender", %w[id])
    when "installation_repositories"
      %w[repositories_added repositories_removed].each do |key|
        fields = key == "repositories_added" ? %w[id name private visibility archived default_branch] : %w[id]
        result[key] = data[key].map { |repository| repository.slice(*fields) } if data[key].is_a?(Array)
      end
    else
      fields = case event
      when "repository" then %w[id name private visibility archived default_branch]
      when "push" then %w[id default_branch]
      else %w[id]
      end
      keep.call("repository", fields)
      keep.call("workflow_run", %w[id]) if event == "workflow_run"
      result.merge!(data.slice("ref")) if event == "push"
      result.merge!(data.slice("number")) if event == "pull_request"
      if event == "issue_comment"
        if data["issue"].is_a?(Hash)
          result["issue"] = data["issue"].slice("number")
          result["issue"]["pull_request"] = true if data["issue"]["pull_request"].present?
        end
        if data["comment"].is_a?(Hash)
          result["comment"] = data["comment"].slice("id", "body", "created_at")
          result["comment"]["user"] = data["comment"]["user"].slice("id", "login") if data["comment"]["user"].is_a?(Hash)
        end
      end
    end
    result
  end

  def self.forget_subject!(owner, installation, personal:)
    scope = where("payload #>> '{installation,account,id}' = :id OR payload #>> '{account,id}' = :id", id: owner.to_s)
    scope = scope.or(where("payload #>> '{installation,id}' = ?", installation.to_s)) if installation
    scope = scope.or(where(event: "github_app_authorization").where("payload #>> '{sender,id}' = ?", owner.to_s)) if personal
    scope.update_all(payload: {}, processed_at: Time.current)
  end

  def self.minimize_stored!
    where.not(processed_at: nil).where.not(payload: {}).in_batches.update_all(payload: {})
    where(processed_at: nil).find_each do |delivery|
      delivery.with_lock do
        next if delivery.processed?
        payload = minimal_payload(delivery.event, delivery.payload)
        installation = payload.dig("installation", "id")
        if installation && Erasure.exists?(installation_key: Erasure.key(:installation, installation))
          delivery.mark_processed!
        elsif payload != delivery.payload
          delivery.update!(payload:)
        end
      end
    end
  end

  # Picks up deliveries whose job was lost, for example during a deploy. A delivery that keeps
  # failing stops being retried after a day.
  def self.retry_stale
    where(processed_at: nil, created_at: 1.day.ago...10.minutes.ago).find_each { GitHub::WebhookJob.perform_later(it) }
  end

  def self.prune
    where(processed_at: ...14.days.ago).or(where(processed_at: nil, created_at: ...14.days.ago)).in_batches.delete_all
  end

  def process!(&handler)
    owner = github_owner_id
    if owner
      Erasure.with_owner(owner) { process_once!(&handler) }
    elsif payload.dig("installation", "id")
      # The installation was never imported or has already been removed.
      process_once!
    else
      process_once!(&handler)
    end
  end

  def processed?
    processed_at.present?
  end

  def mark_processed!
    update!(processed_at: Time.current, payload: {})
  end

  private

  def github_owner_id
    case event
    when "github_app_authorization" then return payload.dig("sender", "id")
    when "installation_target" then return payload.dig("account", "id")
    when "installation"
      owner_id = payload.dig("installation", "account", "id")
      return owner_id if owner_id
    end

    installation_id = payload.dig("installation", "id")
    GitHubInstallation.joins(:account).where(github_id: installation_id).pick("github_accounts.github_id") if installation_id
  end

  def process_once!
    with_lock do
      return if processed?
      yield payload.deep_symbolize_keys if block_given?
      mark_processed!
    end
  end
end

# == Schema Information
#
# Table name: webhook_deliveries
# Database name: primary
#
#  id           :uuid             not null, primary key
#  action       :string
#  event        :enum             not null
#  payload      :jsonb            not null
#  processed_at :datetime
#  created_at   :datetime         not null
#  updated_at   :datetime         not null
#  delivery_id  :string           not null
#
# Indexes
#
#  index_webhook_deliveries_on_delivery_id                  (delivery_id) UNIQUE
#  index_webhook_deliveries_on_processed_at_and_created_at  (processed_at,created_at)
#
