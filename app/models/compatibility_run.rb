class CompatibilityRun < ApplicationRecord
  CHECK_NAME = "Commitkin / downstream compatibility"
  belongs_to :library
  has_many :executions, dependent: :destroy
  delegate :repository, to: :library

  def self.refresh(library, number)
    repo = library.repository
    return if repo.archived? || repo.github_installation.suspended?
    library.with_lock do
      repo.github_installation.with_rest_client do |api|
        pr = api.pull_request(repo.full_name, number)
        runs = library.compatibility_runs.where(number: number)
        eligible = pr.state == "open" && !pr.draft && pr.head.repo&.id == repo.github_id &&
          pr.base.ref == repo.default_branch && pr.base.repo.id == repo.github_id
        current = runs.find_by(base_sha: pr.base.sha, head_sha: pr.head.sha) if eligible
        runs.where.not(status: "superseded").each { |run| run.supersede! unless run == current }
        return unless eligible
        return if current && current.status == "pending"

        merge = pr.merge_commit_sha if pr.mergeable
        if merge
          parents = api.commit(repo.full_name, merge).parents.map(&:sha)
          merge = nil unless parents == [ pr.base.sha, pr.head.sha ]
        end
        run = current || runs.build(base_sha: pr.base.sha, head_sha: pr.head.sha)
        run.executions.destroy_all if current
        run.update!(merge_sha: merge, status: merge ? "pending" : "conflict")
        if merge
          library.consumers.enabled.includes(:repository).each do |consumer|
            execution = run.executions.create!(consumer: consumer, configuration_key: consumer.configuration_key,
              base_sha: run.base_sha, candidate_sha: merge, locked_version: consumer.version, command: consumer.command)
            DispatchJob.perform_later(execution)
          end
        end
        PublishCheckJob.perform_later(run)
        if !merge && pr.mergeable != false && run.created_at > 3.minutes.ago
          PullRequestCheckJob.set(wait: 15.seconds).perform_later(library, number)
        end
      end
    end
  end

  def supersede!
    update!(status: "superseded")
    executions.where(status: "pending").find_each { |execution| execution.finish!("incomplete", "superseded") }
    PublishCheckJob.perform_later(self)
  end

  def verdict
    return "cancelled" if status == "superseded"
    return "neutral" if status == "conflict"
    results = executions.pluck(:status)
    return "in_progress" if results.include?("pending")
    return "failure" if results.include?("regression")
    results.present? && results.all?("pass") ? "success" : "neutral"
  end

  def summary(conclusion = verdict)
    return I18n.t("checks.conflict") if status == "conflict"
    return I18n.t("checks.no_coverage") if conclusion == "neutral" && !executions.exists?
    I18n.t("checks.#{conclusion}")
  end

  def publish!
    with_lock do
      return if repository.github_installation.suspended?
      conclusion = verdict
      options = { external_id: id, details_url: Rails.configuration.x.compatibility_origin + Rails.application.routes.url_helpers.compatibility_run_path(self),
        output: { title: CHECK_NAME, summary: summary(conclusion) } }
      if conclusion == "in_progress"
        options[:status] = "in_progress"
      else
        options.merge!(status: "completed", conclusion: conclusion)
      end
      repository.github_installation.with_rest_client do |api|
        remote_id = check_id || api.check_runs_for_ref(repository.full_name, head_sha, check_name: CHECK_NAME, filter: "all").check_runs.find { |r| r.external_id == id && r.app.id == Rails.configuration.x.github_app.id }&.id
        return if status == "superseded" && !remote_id
        if remote_id
          api.update_check_run(repository.full_name, remote_id, options)
        else
          remote_id = api.create_check_run(repository.full_name, CHECK_NAME, head_sha, options).id
        end
        update!(check_id: remote_id)
      end
    end
  end
end

# == Schema Information
#
# Table name: compatibility_runs
# Database name: primary
#
#  id         :uuid             not null, primary key
#  base_sha   :string           not null
#  head_sha   :string           not null
#  merge_sha  :string
#  number     :integer          not null
#  status     :string           default("pending"), not null
#  created_at :datetime         not null
#  updated_at :datetime         not null
#  check_id   :bigint
#  library_id :uuid             not null
#
# Indexes
#
#  idx_on_library_id_number_base_sha_head_sha_671e616246  (library_id,number,base_sha,head_sha) UNIQUE
#  index_compatibility_runs_on_library_id                 (library_id)
#
# Foreign Keys
#
#  fk_rails_...  (library_id => libraries.id)
#
