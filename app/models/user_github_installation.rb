class UserGitHubInstallation < ApplicationRecord
  self.table_name = "user_github_installations"

  belongs_to :user
  belongs_to :github_installation

  validates :user_id, uniqueness: { scope: :github_installation_id }

  def admin?
    role == "admin"
  end
end

# == Schema Information
#
# Table name: user_github_installations
# Database name: primary
#
#  id                     :uuid             not null, primary key
#  role                   :string
#  synced_at              :datetime         not null
#  created_at             :datetime         not null
#  updated_at             :datetime         not null
#  github_installation_id :uuid             not null
#  user_id                :uuid             not null
#
# Indexes
#
#  index_user_github_installations_on_github_installation_id  (github_installation_id)
#  index_user_github_installations_on_user_and_installation   (user_id,github_installation_id) UNIQUE
#  index_user_github_installations_on_user_id                 (user_id)
#
# Foreign Keys
#
#  fk_rails_...  (github_installation_id => github_installations.id)
#  fk_rails_...  (user_id => users.id)
#
