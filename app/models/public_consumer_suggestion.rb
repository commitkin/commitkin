class PublicConsumerSuggestion < ApplicationRecord
  DISCOVERY_SOURCES = %w[automatic symbol_gap].freeze
  REPO_FORMAT = %r{\A[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+\z}

  belongs_to :library

  scope :active, -> { where(dismissed_at: nil).order(:admission_rank, :id) }
  scope :automatic, -> { where(discovery_source: "automatic") }
  scope :symbol_gap, -> { where(discovery_source: "symbol_gap") }

  validates :repository_full_name, presence: true, format: { with: REPO_FORMAT }, uniqueness: { scope: :library_id, case_sensitive: false }
  validates :canonical_module, presence: true
  validates :discovery_source, inclusion: { in: DISCOVERY_SOURCES }
  validates :admission_rank, numericality: { only_integer: true, greater_than: 0 }
  validates :discovered_at, presence: true

  def dismissed?
    dismissed_at.present?
  end

  def dismiss!
    update!(dismissed_at: Time.current)
  end

  def symbol_gap?
    discovery_source == "symbol_gap"
  end

  def github_url
    "https://github.com/#{repository_full_name}"
  end
end

# == Schema Information
#
# Table name: public_consumer_suggestions
# Database name: primary
#
#  id                   :uuid             not null, primary key
#  admission_rank       :integer          default(1), not null
#  canonical_module     :string           not null
#  dependents_count     :integer          default(0), not null
#  discovered_at        :datetime         not null
#  discovery_source     :string           default("automatic"), not null
#  dismissed_at         :datetime
#  diversity_score      :float            default(0.0), not null
#  linked_tests_count   :integer          default(0), not null
#  matched_gap_symbols  :jsonb            not null
#  module_version       :string
#  new_symbols_count    :integer          default(0), not null
#  reasons              :jsonb            not null
#  repository_full_name :string           not null
#  requires_count       :integer          default(0), not null
#  stars                :integer          default(0), not null
#  symbols              :jsonb            not null
#  vanity_source        :string
#  created_at           :datetime         not null
#  updated_at           :datetime         not null
#  library_id           :uuid             not null
#
# Indexes
#
#  idx_on_library_id_admission_rank_16a5518797        (library_id,admission_rank)
#  idx_on_library_id_repository_full_name_6d1d945d5f  (library_id,repository_full_name) UNIQUE
#
# Foreign Keys
#
#  fk_rails_...  (library_id => libraries.id) ON DELETE => cascade
#
