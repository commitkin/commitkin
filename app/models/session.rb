class Session < ApplicationRecord
  class Expired < StandardError; end

  belongs_to :user

  def verified_for_erasure?
    erasure_verified_at && erasure_verified_at > 5.minutes.ago
  end

  def erase_personal_account!(signed_target)
    with_verified_erasure do
      target = GitHubInstallation.find_signed!(signed_target, purpose: :erase_installation) if signed_target.present?
      Erasure.for_person(user, target:)
    end
  end

  def erase_organization!(installation)
    owner_id = installation.account.github_id
    with_verified_erasure(owner_id) do |session|
      installation.reload
      raise Erasure::Pending unless installation.account.github_id == owner_id
      raise User::Access::Denied unless installation.account.organization? && user.access.organization_owner?(installation, fresh: true)

      session.update!(erasure_verified_at: nil)
      Erasure.remove!(owner_id:, installation_number: installation.github_id)
    end
  end

  private

  def with_verified_erasure(*other_owners)
    Erasure.with_owner(user.github_id, *other_owners) do
      session = user.sessions.lock.find_by(id:) or raise Expired
      raise User::Access::Denied unless session.verified_for_erasure?

      yield session
    end
  end
end

# == Schema Information
#
# Table name: sessions
# Database name: primary
#
#  id                  :uuid             not null, primary key
#  erasure_verified_at :datetime
#  ip_address          :string
#  user_agent          :string
#  created_at          :datetime         not null
#  updated_at          :datetime         not null
#  user_id             :uuid             not null
#
# Indexes
#
#  index_sessions_on_user_id  (user_id)
#
# Foreign Keys
#
#  fk_rails_...  (user_id => users.id) ON DELETE => cascade
#
