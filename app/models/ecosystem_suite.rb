class EcosystemSuite < ApplicationRecord
  NAME_FORMAT = /\A[a-z0-9][a-z0-9._-]{0,63}\z/
  REPO_FORMAT = /\A[A-Za-z0-9_.-]+\/[A-Za-z0-9_.-]+\z/
  BROWSERS = %w[chromium firefox webkit].freeze

  belongs_to :library
  has_many :executions, dependent: :nullify

  scope :enabled, -> { where(enabled: true) }
  scope :ordered, -> { order(:name) }
  scope :persistently_failing, -> { where("consecutive_failures >= ?", 2) }
  scope :flaky_history, -> { where("flaky_count > 0") }

  validates :name, presence: true, format: { with: NAME_FORMAT }, uniqueness: { scope: :library_id }
  validates :repository_full_name, presence: true, format: { with: REPO_FORMAT }
  validates :branch, presence: true
  validates :runtime, presence: true
  validates :timeout_minutes, numericality: { only_integer: true, greater_than: 0, less_than_or_equal_to: 240 }
  validate :browsers_are_supported

  delegate :repository, to: :library

  def configuration_key
    settings = attributes.slice("name", "repository_full_name", "branch", "runtime", "package_manager", "timeout_minutes", "browsers", "config")
    Digest::UUID.uuid_v5(Digest::UUID::URL_NAMESPACE, settings.to_json)
  end

  def record_outcome!(status)
    now = Time.current
    case status.to_s
    when "pass"
      update!(last_status: "pass", consecutive_failures: 0, last_run_at: now)
    when "flaky"
      update!(last_status: "flaky", flaky_count: flaky_count + 1, last_run_at: now)
    when "regression", "baseline_failure", "observed_failure"
      update!(last_status: status.to_s, consecutive_failures: consecutive_failures + 1, last_run_at: now)
    else
      update!(last_status: status.to_s, last_run_at: now)
    end
  end

  def test_commands
    Array(config["test"]).map(&:to_s)
  end

  def build_commands
    Array(config["build"]).map(&:to_s)
  end

  private

  def browsers_are_supported
    invalid = Array(browsers).map(&:to_s) - BROWSERS
    errors.add(:browsers, "contains unsupported browser(s): #{invalid.join(', ')}") if invalid.any?
  end
end

# == Schema Information
#
# Table name: ecosystem_suites
# Database name: primary
#
#  id                   :uuid             not null, primary key
#  branch               :string           default("main"), not null
#  browsers             :jsonb            not null
#  config               :jsonb            not null
#  consecutive_failures :integer          default(0), not null
#  enabled              :boolean          default(TRUE), not null
#  flaky_count          :integer          default(0), not null
#  last_run_at          :datetime
#  last_status          :string
#  name                 :string           not null
#  package_manager      :string
#  repository_full_name :string           not null
#  runtime              :string           default("26"), not null
#  timeout_minutes      :integer          default(30), not null
#  created_at           :datetime         not null
#  updated_at           :datetime         not null
#  library_id           :uuid             not null
#
# Indexes
#
#  index_ecosystem_suites_on_library_id           (library_id)
#  index_ecosystem_suites_on_library_id_and_name  (library_id,name) UNIQUE
#
# Foreign Keys
#
#  fk_rails_...  (library_id => libraries.id)
#
