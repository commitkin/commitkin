module GitHub
  module Webhooks
    class OrganizationHandler
      def self.handle(payload)
        new(payload).handle
      end

      def initialize(payload)
        @payload = payload
      end

      def handle
        case @payload[:action]
        when "member_added", "member_removed"
          handle_member_added
        when "renamed"
          handle_renamed
        else
          nil
        end
      end

      private

      def handle_member_added
        member = member_payload
        unless member
          Rails.logger.info "Organization member payload missing, skipping"
          return
        end

        user = find_user(member)
        unless user
          Rails.logger.info "Organization member #{member[:login] || member[:id]} not found locally"
          return
        end

        UserInstallationsSyncJob.perform_later(user)

        Rails.logger.info "Queued installation sync for user #{user.github_user.login} after organization member_added"
        Rails.event.notify(
          "webhooks.github.organization.member_added",
          distinct_id: "github_user_#{user.github_id}",
          organization_login: organization_login,
          user_github_id: user.github_id,
          user_github_login: user.github_user.login
        )
      end

      def find_user(member)
        User.find_by(github_id: member[:id])
      end

      def handle_renamed
        GitHubOrganization.upsert_from_payload(@payload[:organization])
        Rails.logger.info "Organization renamed to #{@payload.dig(:organization, :login)}"
      end

      def member_payload
        @payload.dig(:membership, :user)
      end

      def organization_login
        @payload.dig(:organization, :login)
      end
    end
  end
end
