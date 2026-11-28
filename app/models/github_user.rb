class GitHubUser < ApplicationRecord
  self.inheritance_column = nil

  has_many :authenticated_users, class_name: "User"
  has_many :github_installations, as: :account
  validates :github_id, presence: true, uniqueness: true
  validates :node_id, presence: true, uniqueness: true
  validates :login, presence: true


  def self.upsert_from_payload(user_payload)
    github_id = GitHub::Identity.id(user_payload)
    login = GitHub::Identity.login(user_payload)
    node_id = GitHub::Identity.node_id(user_payload)

    return nil if github_id.blank? || node_id.blank?

    upsert(
      {
        github_id: github_id,
        node_id: node_id,
        login: login,
        avatar_url: GitHub::Identity.value_for(user_payload, :avatar_url),
        type: GitHub::Identity.value_for(user_payload, :type)
      },
      unique_by: :github_id
    )

    find_by!(github_id: github_id).id
  end
end

# == Schema Information
#
# Table name: github_users
# Database name: primary
#
#  id         :uuid             not null, primary key
#  avatar_url :string
#  login      :string           not null
#  type       :string
#  created_at :datetime         not null
#  updated_at :datetime         not null
#  github_id  :bigint           not null
#  node_id    :string           not null
#
# Indexes
#
#  index_github_users_on_github_id  (github_id) UNIQUE
#  index_github_users_on_login      (login)
#  index_github_users_on_node_id    (node_id) UNIQUE
#
