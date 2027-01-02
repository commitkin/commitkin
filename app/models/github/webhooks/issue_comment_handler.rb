module GitHub
  module Webhooks
    class IssueCommentHandler
      COMMAND_RE = /\A\/(?:ecosystem-ci|commitkin)\s+run(?:\s+([^\r\n]+))?/i
      ALLOWED_PERMISSIONS = %w[admin maintain write triage].freeze

      def self.handle(payload)
        new(payload).handle
      end

      def initialize(payload)
        @payload = payload.deep_symbolize_keys
      end

      def handle
        return unless @payload[:action] == "created"
        return unless @payload.dig(:issue, :pull_request).present?

        body = @payload.dig(:comment, :body).to_s.strip
        match = COMMAND_RE.match(body)
        return unless match

        repository = Repository.find_from_webhook(@payload)
        library = repository&.library
        return unless library && !repository.archived? && !repository.github_installation.suspended?

        login = @payload.dig(:comment, :user, :login).to_s
        comment_id = @payload.dig(:comment, :id)
        comment_created_at = parse_time(@payload.dig(:comment, :created_at))
        pr_number = Integer(@payload.dig(:issue, :number))
        requested_suites = parse_suites(match[1])

        repository.github_installation.with_rest_client do |api|
          unless authorized_commenter?(api, repository.full_name, login)
            react_safely(api, repository.full_name, comment_id, "-1")
            return
          end

          pr = api.pull_request(repository.full_name, pr_number)
          pushed_at = parse_time(pr.dig(:head, :repo, :pushed_at) || pr.dig("head", "repo", "pushed_at"))
          if pushed_at && comment_created_at && pushed_at > comment_created_at
            react_safely(api, repository.full_name, comment_id, "+1")
            api.add_comment(repository.full_name, pr_number,
              "Security warning: PR was updated after the trigger comment was posted. Review the latest commit and re-run.")
            return
          end

          library.trigger_ecosystem_run!(
            trigger: :comment,
            number: pr_number,
            base_sha: pr.dig(:base, :sha) || pr.dig("base", "sha"),
            head_sha: pr.dig(:head, :sha) || pr.dig("head", "sha"),
            ref: pr.dig(:head, :ref) || pr.dig("head", "ref"),
            mode: "single",
            suite_names: requested_suites,
            triggered_by_login: login,
            trigger_comment_id: comment_id
          )
          react_safely(api, repository.full_name, comment_id, "+1")
        rescue Library::InvalidEcosystemRun
          react_safely(api, repository.full_name, comment_id, "confused")
        end
      end

      private

      def authorized_commenter?(api, full_name, login)
        return false if login.blank?

        level = api.permission_level(full_name, login)
        perm = level[:permission].to_s
        return true if ALLOWED_PERMISSIONS.include?(perm)

        perms = level.dig(:user, :permissions)
        Boolean(perms && (perms[:triage] || perms[:push] || perms[:maintain] || perms[:admin]))
      rescue Octokit::NotFound, Octokit::Forbidden => error
        raise if Octokit::RATE_LIMITED_ERRORS.any? { error.is_a?(it) }
        false
      end

      def react_safely(api, full_name, comment_id, content)
        return unless comment_id

        api.create_issue_comment_reaction(full_name, comment_id, content)
      rescue Octokit::Error
        nil
      end

      def parse_suites(raw)
        tokens = raw.to_s.strip.split(/\s+/).reject { it.blank? || it == "-" }
        tokens.presence
      end

      def parse_time(value)
        return value if value.is_a?(Time) || value.is_a?(ActiveSupport::TimeWithZone)
        return if value.blank?

        Time.iso8601(value.to_s)
      rescue ArgumentError
        nil
      end

      def Boolean(val)
        !!val
      end
    end
  end
end
