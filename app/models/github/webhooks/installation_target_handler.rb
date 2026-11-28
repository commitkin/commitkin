module GitHub
  module Webhooks
    class InstallationTargetHandler
      def self.handle(payload)
        new(payload).handle
      end

      def initialize(payload)
        @payload = payload
      end

      def handle
        case @payload[:action]
        when "renamed"
          handle_renamed
        else
          Rails.logger.info "Unhandled installation_target action: #{@payload[:action]}"
        end
      end

      private

      def handle_renamed
        github_id = account[:id]
        new_login = account[:login]

        account_type = account[:type]
        case account_type
        when "User"
          GitHubUser.upsert_from_payload(account)
        when "Organization"
          GitHubOrganization.upsert_from_payload(account)
        end

        installation = GitHubInstallation.find_by(github_id: installation_github_id)
        return unless installation.account_type == account_type

        old_login = installation.account.login
        Rails.logger.info "Updated installation #{installation.github_id} account login from #{old_login} to #{new_login}"

        Rails.event.notify(
          "webhooks.github.installation_target.renamed",
          distinct_id: "installation_#{installation_github_id}",
          account_id: github_id,
          account_type: account_type,
          new_login: new_login
        )
      end

      def installation_github_id
        @payload.dig(:installation, :id)
      end

      def account
        @payload[:account]
      end
    end
  end
end
