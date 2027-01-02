class Comparison < ApplicationRecord
  CHECK_NAME = "Commitkin / downstream compatibility"
  ADVISORY_NAME = "Commitkin / opted-in consumers"
  MERGE_WAIT = 3.minutes

  belongs_to :library
  belongs_to :fork_approved_by, class_name: "User", optional: true
  belongs_to :ecosystem_schedule, optional: true
  has_many :executions, dependent: :destroy
  delegate :repository, to: :library

  # Open run pages refetch through their viewer's own access as the comparison advances.
  broadcasts_refreshes

  enum :status, %w[awaiting_merge awaiting_approval running completed conflict superseded].index_by(&:itself), validate: true
  enum :conclusion, %w[success failure neutral cancelled].index_by(&:itself), prefix: true, validate: { allow_nil: true }
  enum :trigger, %w[pull_request schedule manual comment].index_by(&:itself), prefix: true, validate: true

  scope :latest_per_library, -> { select("DISTINCT ON (comparisons.library_id) comparisons.*").order(:library_id, created_at: :desc) }

  def self.visible_to(repositories)
    consumer_comparisons = Execution.where(advisory: true, consumer: Consumer.where(repository: repositories)).select(:comparison_id)
    where(library: Library.where(repository: repositories)).or(where(id: consumer_comparisons))
  end

  def self.current_for(producer)
    trigger_pull_request.joins(library: :repository).merge(Repository.with_full_name(producer)).where.not(status: :superseded)
  end

  # Brings the PR's comparisons up to date and returns the one for its current revision, if any.
  # An approval applies only while that same comparison is still current.
  def self.refresh(library, number, approval: nil, approver: nil)
    repo = library.repository
    return if repo.archived? || repo.github_installation.suspended?

    library.with_lock do
      repo.github_installation.with_rest_client do |api|
        pr = PullRequest.new(api.pull_request(repo.full_name, number), repo)
        consumers = library.eligible_consumers(fork: pr.fork?)
        comparisons = library.comparisons.trigger_pull_request.where(number:)
        current = comparisons.find_or_initialize_by(base_sha: pr.base_sha, head_sha: pr.head_sha) if pr.eligible? && (consumers.any? || !pr.fork?)
        comparisons.where.not(status: :superseded).each { it.supersede! unless it == current }
        current&.advance(pr, consumers, api, approver: (approver if approval == current))
        current
      end
    end
  end

  # Verdicts for a list without loading each comparison's executions.
  def self.verdicts(comparisons)
    return {} if comparisons.empty?

    running = comparisons.select(&:running?)
    statuses = running.any? ? Execution.internal.latest_attempts.where(comparison: running).distinct.pluck(:comparison_id, :status).group_by(&:first) : {}
    comparisons.index_with { it.verdict(statuses.fetch(it.id, []).map(&:last)) }
  end

  def retryable_executions
    return executions.none unless completed? && !trigger_pull_request?

    executions.latest_attempts.where(ecosystem_suite: library.ecosystem_suites.enabled)
      .where(status: %w[regression observed_failure baseline_failure flaky incomplete])
  end

  def retry_failed!(execution_id: nil)
    with_lock do
      failed = retryable_executions
      failed = failed.where(id: execution_id) if execution_id
      attempts = failed.to_a
      return [] if attempts.empty?

      update!(status: :running, conclusion: nil, completed_at: nil)
      PublishCheckJob.perform_later(self)
      attempts.map do |previous|
        attributes = previous.attributes.slice("ecosystem_suite_id", "configuration_key", "command", "locked_version",
          "base_sha", "candidate_sha", "execution_mode")
        execution = executions.create!(attributes.merge(kind: :comparison, attempt: previous.attempt + 1))
        DispatchJob.perform_later(execution)
        execution
      end
    end
  end

  def approve_fork!(user)
    self.class.refresh(library, number, approval: self, approver: user)
  end

  def supersede!
    update!(status: :superseded, conclusion: nil, completed_at: nil, fork_approved_at: nil, fork_approved_by: nil)
    executions.pending.find_each { it.finish!("incomplete", "superseded") }
    PublishCheckJob.perform_later(self)
  end

  def advance(pr, consumers, api, approver: nil)
    return if running? || completed? || (awaiting_approval? && !approver)

    merge = pr.verified_merge_sha(api)
    executions.delete_all if superseded?
    self.advisory_check_run_id = nil if pr.fork? && merge_sha != merge
    self.fork_approved_at, self.fork_approved_by = Time.current, approver if approver && merge
    update!(merge_sha: merge, fork: pr.fork?, status: next_status(pr, merge), conclusion: nil, completed_at: nil)
    dispatch(consumers) if running?
    PublishCheckJob.perform_later(self)
  end

  def verdict(results = nil)
    return "cancelled" if superseded?
    return "neutral" if conflict?
    return conclusion if completed?
    return "in_progress" unless running?

    results ||= executions.internal.latest_attempts.distinct.pluck(:status)
    return "in_progress" if results.include?("pending")
    return "failure" if results.intersect?(%w[regression observed_failure])
    results.present? && results.all?("pass") ? "success" : "neutral"
  end

  def advisory?
    !repository.private? && (fork? || advisory_check_run_id? || executions.advisory.exists?)
  end

  def publish!
    with_lock do
      settle
      return if repository.github_installation.suspended?

      output = CheckOutput.new(self, fresh: true)
      repository.github_installation.with_rest_client do |api|
        unless fork?
          result = verdict
          publish_check(api, trigger_pull_request? ? CHECK_NAME : "Commitkin / ecosystem CI", :check_run_id, result, output.github_summary(result))
        end
        if advisory?
          state = executions.advisory.pending.exists? ? "in_progress" : "neutral"
          publish_check(api, ADVISORY_NAME, :advisory_check_run_id, state, output.advisory_summary)
        end
      end
    end
  end

  private

  def next_status(pr, merge)
    if merge.nil?
      pr.mergeability_pending? && (new_record? || created_at > MERGE_WAIT.ago) ? :awaiting_merge : :conflict
    elsif pr.fork? && !fork_approved_at?
      :awaiting_approval
    else
      :running
    end
  end

  def dispatch(consumers)
    recipes_by_repo = SetupRecipe.latest_by_consumer_repo(library.ecosystem, consumers.map { it.repository.full_name })
    library.dispatch_order(consumers).each do |consumer|
      execution = executions.find_or_initialize_by(consumer:)
      next if execution.persisted?

      setup_recipe = recipes_by_repo[consumer.repository.full_name.downcase]
      execution.update!(kind: :comparison, configuration_key: consumer.configuration_key, advisory: consumer.enrollment_id?,
        base_sha:, candidate_sha: merge_sha, locked_version: consumer.locked_version,
        command: consumer.effective_command(setup_recipe:))
      DispatchJob.perform_later(execution)
    end
  end

  # The internal verdict is fixed once every execution, including advisory ones, has finished.
  def settle
    return unless running? && !executions.pending.exists?

    update!(status: :completed, completed_at: Time.current, conclusion: verdict)
    if executions.where.not(status: %w[pending incomplete]).exists?
      library.count_first_check!
    end
    library.notification_channels.enabled.find_each { NotifyComparisonJob.perform_later(self, it) }
  end

  def publish_check(api, name, column, conclusion, description)
    options = { external_id: id, details_url: Rails.configuration.x.compatibility_origin + Rails.application.routes.url_helpers.comparison_path(self),
      output: { title: name, summary: description } }
    if conclusion == "in_progress"
      options[:status] = "in_progress"
    else
      options.merge!(status: "completed", conclusion: conclusion)
    end
    # A fork's test merge belongs to the producer repository where the App is installed.
    revision = fork? ? merge_sha : head_sha
    return unless revision
    remote_id = self[column] || api.check_runs_for_ref(repository.full_name, revision, check_name: name, filter: "all").check_runs.find { |r| r.external_id == id && r.app.id == Rails.configuration.x.github_app.id }&.id
    return if superseded? && !remote_id
    if remote_id
      api.update_check_run(repository.full_name, remote_id, options)
    else
      update!(column => api.create_check_run(repository.full_name, name, revision, options).id)
    end
  end
end

# == Schema Information
#
# Table name: comparisons
# Database name: primary
#
#  id                    :uuid             not null, primary key
#  base_sha              :string           not null
#  completed_at          :datetime
#  conclusion            :enum
#  fork                  :boolean          default(FALSE), not null
#  fork_approved_at      :datetime
#  head_sha              :string           not null
#  merge_sha             :string
#  mode                  :string           default("differential"), not null
#  number                :integer
#  ref                   :string
#  rolldown_ref          :string
#  status                :enum             default("awaiting_merge"), not null
#  trigger               :enum             default("pull_request"), not null
#  triggered_by_login    :string
#  created_at            :datetime         not null
#  updated_at            :datetime         not null
#  advisory_check_run_id :bigint
#  check_run_id          :bigint
#  ecosystem_schedule_id :uuid
#  fork_approved_by_id   :uuid
#  library_id            :uuid             not null
#  summary_comment_id    :bigint
#  trigger_comment_id    :bigint
#
# Indexes
#
#  index_comparisons_on_comment                    (library_id,trigger_comment_id) UNIQUE WHERE (trigger = 'comment'::comparison_trigger)
#  index_comparisons_on_ecosystem_schedule_id      (ecosystem_schedule_id)
#  index_comparisons_on_library_id_and_created_at  (library_id,created_at)
#  index_comparisons_on_pull_request_revision      (library_id,number,base_sha,head_sha) UNIQUE WHERE ((number IS NOT NULL) AND (trigger = 'pull_request'::comparison_trigger))
#
# Foreign Keys
#
#  fk_rails_...  (ecosystem_schedule_id => ecosystem_schedules.id) ON DELETE => nullify
#  fk_rails_...  (fork_approved_by_id => users.id) ON DELETE => nullify
#  fk_rails_...  (library_id => libraries.id)
#
