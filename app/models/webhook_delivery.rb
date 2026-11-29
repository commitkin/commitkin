class WebhookDelivery < ApplicationRecord
  EVENTS = %w[installation installation_repositories installation_target repository push pull_request workflow_run github_app_authorization]

  enum :event, EVENTS.index_by(&:itself), validate: true

  validates :delivery_id, presence: true

  # GitHub redelivers with the same delivery id, so only the first copy is stored and processed.
  def self.receive!(delivery_id:, event:, action:, payload:)
    inserted = insert({ delivery_id:, event:, action:, payload: }, unique_by: :delivery_id, returning: :id)
    return if inserted.empty?

    find(inserted.first.fetch("id")).tap { GitHub::WebhookJob.perform_later(it) }
  end

  # Picks up deliveries whose job was lost, for example during a deploy. A delivery that keeps
  # failing stops being retried after a day.
  def self.retry_stale
    where(processed_at: nil, created_at: 1.day.ago...10.minutes.ago).find_each { GitHub::WebhookJob.perform_later(it) }
  end

  def self.prune
    where(processed_at: ...14.days.ago).in_batches.delete_all
  end

  def processed?
    processed_at.present?
  end

  def mark_processed!
    update!(processed_at: Time.current)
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
