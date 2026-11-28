class WebhookDelivery < ApplicationRecord
  enum :event, {
    installation: 0,
    installation_repositories: 1,
    push: 2,
    pull_request: 3,
    repository: 4,
    organization: 5,
    github_app_authorization: 6,
    installation_target: 7,
    workflow_run: 8
  }, validate: true

  validates :delivery_id, presence: true, uniqueness: true

  scope :processed, -> { where.not(processed_at: nil) }
  scope :unprocessed, -> { processed.invert_where }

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
#  event        :integer          default("installation"), not null
#  payload      :jsonb            not null
#  processed_at :datetime
#  created_at   :datetime         not null
#  updated_at   :datetime         not null
#  delivery_id  :string           not null
#
# Indexes
#
#  index_webhook_deliveries_on_delivery_id  (delivery_id) UNIQUE
#
