# The GitHub user or organization that owns an installation, or that an enrollment names before
# it installs Commitkin. A row records identity only; access always comes from User::Access.
class GitHubAccount < ApplicationRecord
  has_one :installation, class_name: "GitHubInstallation", foreign_key: :account_id, dependent: :destroy

  enum :kind, { user: "user", organization: "organization" }, validate: true

  validates :github_id, presence: true, uniqueness: true
  validates :login, presence: true

  def self.upsert_from_payload!(payload, installing: false)
    number = payload.fetch(:id)
    Erasure.with_owner(number) do
      account = find_or_initialize_by(github_id: number)
      if !installing && account.new_record? && Erasure.exists?(owner_key: Erasure.key(:owner, number))
        raise ActiveRecord::RecordNotFound
      end
      account.update!(login: payload.fetch(:login), kind: payload.fetch(:type).downcase)
      account
    end
  end
end

# == Schema Information
#
# Table name: github_accounts
# Database name: primary
#
#  id         :uuid             not null, primary key
#  kind       :enum             not null
#  login      :string           not null
#  created_at :datetime         not null
#  updated_at :datetime         not null
#  github_id  :bigint           not null
#
# Indexes
#
#  index_github_accounts_on_github_id    (github_id) UNIQUE
#  index_github_accounts_on_lower_login  (lower((login)::text))
#
