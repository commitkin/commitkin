class NotificationChannel < ApplicationRecord
  KINDS = %w[discord].freeze
  EVENTS = %w[completed regression scheduled].freeze

  belongs_to :library
  encrypts :webhook_url

  scope :enabled, -> { where(enabled: true) }

  validates :name, presence: true, uniqueness: { scope: :library_id }
  validates :kind, inclusion: { in: KINDS }
  validates :webhook_url, presence: true
  validate :webhook_url_must_be_allowed
  validate :events_must_be_supported

  def deliver_comparison!(comparison, run_url:)
    return unless enabled? && subscribes_to?(comparison)

    color = case comparison.conclusion
    when "success" then 0x57ab5a
    when "failure" then 0xe5534b
    else 0x768390
    end
    emoji = case comparison.conclusion
    when "success" then ":white_check_mark:"
    when "failure" then ":x:"
    else ":stop_button:"
    end

    client = DiscordWebhookClient.new(webhook_url:)
    client.send_embed(
      username: "Commitkin (#{comparison.library.name})",
      title: "#{emoji} #{comparison.library.repository.full_name} — #{comparison.conclusion || comparison.status}",
      description: "[Open run](#{run_url}) • Trigger: `#{comparison.trigger}` • Ref: `#{comparison.ref.presence || comparison.head_sha.first(7)}`",
      color:
    )
    update!(last_notified_at: Time.current, last_error: nil)
  rescue StandardError => error
    update!(last_error: error.message.to_s.first(250))
    raise
  end

  def subscribes_to?(comparison)
    list = Array(events).map(&:to_s)
    return true if list.include?("completed")
    return true if list.include?("regression") && comparison.conclusion_failure? && comparison.executions.latest_attempts.regression.exists?
    return true if list.include?("scheduled") && comparison.trigger_schedule?

    false
  end

  private

  def webhook_url_must_be_allowed
    return if webhook_url.blank?

    errors.add(:webhook_url, "must be a valid https://discord.com/api/webhooks/... URL") unless DiscordWebhookClient.valid_url?(webhook_url)
  end

  def events_must_be_supported
    invalid = Array(events).map(&:to_s) - EVENTS
    errors.add(:events, "contains unsupported event(s): #{invalid.join(', ')}") if invalid.any?
  end
end

# == Schema Information
#
# Table name: notification_channels
# Database name: primary
#
#  id               :uuid             not null, primary key
#  enabled          :boolean          default(TRUE), not null
#  events           :jsonb            not null
#  kind             :string           default("discord"), not null
#  last_error       :string
#  last_notified_at :datetime
#  name             :string           not null
#  webhook_url      :text             not null
#  created_at       :datetime         not null
#  updated_at       :datetime         not null
#  library_id       :uuid             not null
#
# Indexes
#
#  index_notification_channels_on_library_id           (library_id)
#  index_notification_channels_on_library_id_and_name  (library_id,name) UNIQUE
#
# Foreign Keys
#
#  fk_rails_...  (library_id => libraries.id)
#
