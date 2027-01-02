require "fugit"

class EcosystemSchedule < ApplicationRecord
  MODES = %w[single differential].freeze

  belongs_to :library
  has_many :comparisons, dependent: :nullify

  scope :enabled, -> { where(enabled: true) }
  scope :due, ->(at = Time.current) { enabled.where(next_run_at: ..at) }

  validates :name, presence: true, uniqueness: { scope: :library_id }
  validates :cron, presence: true
  validates :ref, presence: true
  validates :mode, inclusion: { in: MODES }
  validate :cron_must_be_valid

  before_save :compute_next_run_at, if: -> { enabled? && (will_save_change_to_cron? || will_save_change_to_enabled? || next_run_at.nil?) }

  def self.dispatch_due!(now: Time.current)
    dispatched = 0
    due(now).find_each do |schedule|
      schedule.with_lock do
        next unless schedule.enabled? && schedule.next_run_at && schedule.next_run_at <= now

        begin
          schedule.trigger!(now:)
          dispatched += 1
        rescue Library::InvalidEcosystemRun => error
          Rails.error.report(error, handled: true, context: { schedule_id: schedule.id })
          schedule.update!(next_run_at: schedule.parsed_cron.next_time(now).to_t)
        end
      end
    end
    dispatched
  end

  def trigger!(now: Time.current)
    transaction do
      update!(last_run_at: now, next_run_at: parsed_cron&.next_time(now)&.to_t)
      library.trigger_ecosystem_run!(
        trigger: :schedule,
        ref:,
        mode:,
        suite_names: Array(suite_names).presence,
        schedule: self
      )
    end
  end

  def parsed_cron
    Fugit.parse_cron(cron.to_s.strip)
  end

  private

  def cron_must_be_valid
    errors.add(:cron, "must be a valid 5-field cron expression") unless parsed_cron
  end

  def compute_next_run_at
    self.next_run_at = parsed_cron&.next_time(Time.current)&.to_t
  end
end

# == Schema Information
#
# Table name: ecosystem_schedules
# Database name: primary
#
#  id           :uuid             not null, primary key
#  cron         :string           not null
#  enabled      :boolean          default(TRUE), not null
#  last_run_at  :datetime
#  mode         :string           default("single"), not null
#  name         :string           not null
#  next_run_at  :datetime
#  ref          :string           default("main"), not null
#  rolldown_ref :string
#  suite_names  :jsonb            not null
#  created_at   :datetime         not null
#  updated_at   :datetime         not null
#  library_id   :uuid             not null
#
# Indexes
#
#  index_ecosystem_schedules_on_enabled_and_next_run_at  (enabled,next_run_at)
#  index_ecosystem_schedules_on_library_id               (library_id)
#  index_ecosystem_schedules_on_library_id_and_name      (library_id,name) UNIQUE
#
# Foreign Keys
#
#  fk_rails_...  (library_id => libraries.id)
#
