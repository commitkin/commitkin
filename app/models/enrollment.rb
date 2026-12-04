# An opt-in between a public gem and an app owned by someone else. Both owners approve: the gem
# maintainer through the producer repository, and the app maintainer by consenting with a specific
# app, lockfile and visibility. GitHub ids identify each side because either may not have
# installed Commitkin yet.
class Enrollment < ApplicationRecord
  DEFAULT_LOCKFILE = "Gemfile.lock"

  belongs_to :producer, class_name: "Repository", primary_key: :github_id, foreign_key: :producer_github_id, optional: true
  belongs_to :app, class_name: "Repository", primary_key: :github_id, foreign_key: :consumer_github_id, optional: true
  belongs_to :producer_account, class_name: "GitHubAccount"
  belongs_to :consumer_account, class_name: "GitHubAccount"
  belongs_to :producer_approved_by, class_name: "User", optional: true
  belongs_to :consumer_approved_by, class_name: "User", optional: true
  has_many :consumers, dependent: :destroy

  # Both maintainers' open enrollment pages refetch when either side approves or changes it.
  broadcasts_refreshes

  enum :consented_visibility, { public: "public", private: "private" }, prefix: :consented, scopes: false, validate: { allow_nil: true }

  normalizes :lockfile, with: -> { it.strip }

  validates :lockfile, format: { with: %r{\A(?:[\w.-]+/)*#{Regexp.union(Library::LOCKFILES.values.flatten)}\z} }, allow_nil: true
  validate do
    errors.add(:lockfile, :invalid) if lockfile.to_s.split("/").intersect?(%w[. ..])
    # Only a consent can fix the lockfile, so other updates such as producer approval keep it.
    if will_save_change_to_lockfile? && lockfile.present? && producer&.library && producer.library.lockfile_names.exclude?(File.basename(lockfile))
      errors.add(:lockfile, :invalid)
    end
    errors.add(:app, :invalid) if consumer_account_id == producer_account_id
  end

  # Both approvals hold, the producer is still a public repository of the approving owner, and the
  # app still has the visibility its owner consented to. Either installation being suspended,
  # either repository being archived, or a transfer to another owner ends the enrollment.
  scope :active, -> {
    where.not(producer_approved_at: nil).where.not(consumer_approved_at: nil).joins(<<~SQL)
      JOIN repositories enrolled_producers ON enrolled_producers.github_id = enrollments.producer_github_id
        AND NOT enrolled_producers.private AND NOT enrolled_producers.archived
      JOIN github_installations enrolled_producer_installations ON enrolled_producer_installations.id = enrolled_producers.github_installation_id
        AND enrolled_producer_installations.suspended_at IS NULL AND enrolled_producer_installations.account_id = enrollments.producer_account_id
      JOIN repositories enrolled_apps ON enrolled_apps.github_id = enrollments.consumer_github_id
        AND NOT enrolled_apps.archived AND enrolled_apps.private = (enrollments.consented_visibility = 'private')
      JOIN github_installations enrolled_app_installations ON enrolled_app_installations.id = enrolled_apps.github_installation_id
        AND enrolled_app_installations.suspended_at IS NULL AND enrolled_app_installations.account_id = enrollments.consumer_account_id
    SQL
  }

  # The gem maintainer invites a named public app, or an owner who later picks their own app.
  # Targets are resolved with the maintainer's own GitHub token.
  def self.invite!(library, target, by:)
    target = target.strip
    repo = library.repository
    raise ActiveRecord::RecordNotFound if repo.private?

    client = by.github_client
    if target.include?("/")
      remote = public_repository(client, target)
      owner = GitHubAccount.upsert_from_payload!(remote.owner.to_h)
      key = { consumer_github_id: remote.id }
    else
      unavailable! unless target.match?(/\A[\w-]+\z/)
      remote = GitHub::API.unless_denied { client.user(target) } || unavailable!
      owner = GitHubAccount.upsert_from_payload!(remote.to_h)
      key = { consumer_account_id: owner.id, consumer_github_id: nil }
    end
    repo.with_current_installation do
      enrollment = repo.producer_enrollments.lock.find_or_create_by!(**key) do |record|
        record.assign_attributes(producer_account: repo.github_installation.account, producer_name: repo.name, consumer_account: owner)
      end
      raise ActiveRecord::RecordNotFound unless enrollment.consumer_account == owner
      enrollment.approve_producer!(repo, by:)
    end
  end

  # The app maintainer asks to test their app against a public gem.
  def self.request!(app, target, by:, **options)
    remote = public_repository(by.github_client, target.strip)
    producer_account = GitHubAccount.upsert_from_payload!(remote.owner.to_h)
    app.with_current_installation do
      enrollment = app.app_enrollments.lock.find_or_create_by!(producer_github_id: remote.id) do |record|
        record.assign_attributes(producer_name: remote.name, producer_account:, consumer_account: app.github_installation.account)
      end
      raise ActiveRecord::RecordNotFound unless enrollment.producer_account == producer_account
      enrollment.approve_consumer!(app, by:, **options)
    end
  end

  def self.public_repository(client, name)
    unavailable! unless name.match?(%r{\A[\w-]+/[\w.-]+\z})
    repo = GitHub::API.unless_denied { client.repository(name) }
    repo&.visibility == "public" ? repo : unavailable!
  end
  private_class_method :public_repository

  def self.unavailable!
    raise ActiveRecord::RecordInvalid.new(new.tap { it.errors.add(:base, :target_unavailable) })
  end
  private_class_method :unavailable!

  def approve_producer!(repo, by:)
    repo.with_current_installation do
      with_lock do
        raise ActiveRecord::RecordNotFound unless producer_repository?(repo) && repo.library
        self.producer_approved_by = by unless producer_approved_at?
        self.producer_approved_at ||= Time.current
        update!(producer_name: repo.name)
        schedule_discovery
        self
      end
    end
  end

  def approve_consumer!(repo, by:, lockfile:, allow_forks:)
    repo.with_current_installation do
      with_lock do
        raise ActiveRecord::RecordNotFound unless consumer_repository?(repo)
        existing = repo.app_enrollments.lock.find_by(producer_github_id:) unless consumer_github_id?
        if existing
          raise ActiveRecord::RecordNotFound unless existing.producer_account_id == producer_account_id && existing.consumer_repository?(repo)
          existing.producer_approved_by ||= producer_approved_by
          existing.producer_approved_at ||= producer_approved_at
          existing.record_consent!(repo, by, lockfile, allow_forks)
          destroy!
          existing
        else
          record_consent!(repo, by, lockfile, allow_forks)
        end
      end
    end
  end

  def disconnect!(repo)
    repo.with_current_installation do
      with_lock do
        raise ActiveRecord::RecordNotFound unless producer_repository?(repo) || consumer_repository?(repo)
        destroy!
      end
    end
  end

  def active?
    persisted? && self.class.active.exists?(id)
  end

  # Statuses for a list with one query for which enrollments are active.
  def self.statuses(enrollments)
    active_ids = active.where(id: enrollments).ids.to_set
    enrollments.index_with { it.status(active: active_ids.include?(it.id)) }
  end

  def status(active: active?)
    if !producer_approved? then "awaiting_producer"
    elsif !consumer_approved? then "awaiting_consumer"
    elsif active then "active"
    else "inactive"
    end
  end

  def producer_approved?
    producer_approved_at?
  end

  def consumer_approved?
    consumer_approved_at?
  end

  def producer_full_name
    producer&.full_name || "#{producer_account.login}/#{producer_name}"
  end

  # The registered package's first lockfile name, or a Gemfile.lock before the package is known.
  def default_lockfile
    producer&.library&.lockfile_names&.first || DEFAULT_LOCKFILE
  end

  def public_app_name
    app.full_name if consented_public? && app && !app.private? && app.github_visibility_matches?
  end

  # A visibility change needs the app maintainer's consent again.
  def pause!
    consumers.destroy_all
    update!(consented_visibility: nil, consumer_approved_at: nil, consumer_approved_by: nil, allow_forks: false)
  end

  def producer_repository?(repo)
    repo.github_id == producer_github_id && !repo.private? && repo.github_installation.account_id == producer_account_id
  end

  def consumer_repository?(repo)
    repo.github_installation.account_id == consumer_account_id && (consumer_github_id.nil? || consumer_github_id == repo.github_id)
  end

  def record_consent!(repo, by, lockfile, allow_forks)
    assign_attributes(app: repo, consented_visibility: repo.private? ? "private" : "public", lockfile:, allow_forks:,
      consumer_approved_at: Time.current, consumer_approved_by: by)
    if persisted? && (will_save_change_to_lockfile? || will_save_change_to_consented_visibility?)
      consumers.destroy_all
    elsif will_save_change_to_allow_forks? && !allow_forks?
      Execution.pending.where(consumer: consumers, comparison: Comparison.where(fork: true)).find_each do |execution|
        execution.finish!("incomplete", "coverage_changed")
      end
    end
    save!
    schedule_discovery
    self
  rescue ActiveRecord::RecordNotUnique
    # A named invitation for this app can arrive while an owner invitation is being claimed.
    errors.add(:app, :taken)
    raise ActiveRecord::RecordInvalid.new(self)
  end

  private

  def schedule_discovery
    DiscoveryJob.perform_later(app) if active?
  end
end

# == Schema Information
#
# Table name: enrollments
# Database name: primary
#
#  id                      :uuid             not null, primary key
#  allow_forks             :boolean          default(FALSE), not null
#  consented_visibility    :enum
#  consumer_approved_at    :datetime
#  lockfile                :string
#  producer_approved_at    :datetime
#  producer_name           :string           not null
#  created_at              :datetime         not null
#  updated_at              :datetime         not null
#  consumer_account_id     :uuid             not null
#  consumer_approved_by_id :uuid
#  consumer_github_id      :bigint
#  producer_account_id     :uuid             not null
#  producer_approved_by_id :uuid
#  producer_github_id      :bigint           not null
#
# Indexes
#
#  index_enrollments_on_consumer_account_id                        (consumer_account_id)
#  index_enrollments_on_consumer_github_id                         (consumer_github_id)
#  index_enrollments_on_id_and_lockfile                            (id,lockfile) UNIQUE
#  index_enrollments_on_owner_invitation                           (producer_github_id,consumer_account_id) UNIQUE WHERE (consumer_github_id IS NULL)
#  index_enrollments_on_producer_account_id                        (producer_account_id)
#  index_enrollments_on_producer_github_id_and_consumer_github_id  (producer_github_id,consumer_github_id) UNIQUE WHERE (consumer_github_id IS NOT NULL)
#
# Foreign Keys
#
#  fk_rails_...  (consumer_account_id => github_accounts.id)
#  fk_rails_...  (consumer_approved_by_id => users.id) ON DELETE => nullify
#  fk_rails_...  (producer_account_id => github_accounts.id)
#  fk_rails_...  (producer_approved_by_id => users.id) ON DELETE => nullify
#
