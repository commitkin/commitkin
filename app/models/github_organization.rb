class GitHubOrganization < ApplicationRecord
  has_many :github_installations, as: :account

  validates :github_id, presence: true, uniqueness: true
  validates :node_id, presence: true, uniqueness: true
  validates :login, presence: true

  def self.upsert_from_payload(org_payload)
    github_id = GitHub::Identity.id(org_payload)
    login = GitHub::Identity.login(org_payload)
    node_id = GitHub::Identity.node_id(org_payload)

    upsert(
      {
        github_id: github_id,
        node_id: node_id,
        login: login,
        avatar_url: GitHub::Identity.value_for(org_payload, :avatar_url)
      },
      unique_by: :github_id
    )

    find_by(github_id: github_id).id
  end
end

# == Schema Information
#
# Table name: github_organizations
# Database name: primary
#
#  id         :uuid             not null, primary key
#  avatar_url :string
#  login      :string           not null
#  created_at :datetime         not null
#  updated_at :datetime         not null
#  github_id  :bigint           not null
#  node_id    :string           not null
#
# Indexes
#
#  index_github_organizations_on_github_id  (github_id) UNIQUE
#  index_github_organizations_on_login      (login)
#  index_github_organizations_on_node_id    (node_id) UNIQUE
#
