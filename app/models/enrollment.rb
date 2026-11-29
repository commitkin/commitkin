class Enrollment < ApplicationRecord
  belongs_to :producer, class_name: "Repository", primary_key: :github_id, foreign_key: :producer_github_id, optional: true
  belongs_to :app, class_name: "Repository", primary_key: :github_id, foreign_key: :consumer_github_id, optional: true
  has_many :consumers, dependent: :destroy

  validates :lockfile, format: { with: %r{\A(?:[\w.-]+/)*Gemfile\.lock\z} }, allow_nil: true
  validate do
    errors.add(:lockfile, :invalid) if lockfile.to_s.split("/").intersect?(%w[. ..])
    errors.add(:app, :invalid) if consumer_owner_id == producer_owner_id
  end

  def self.for_repositories(repositories, owner_ids:)
    ids = repositories.select(:github_id)
    where(producer_github_id: ids).or(where(consumer_github_id: ids)).or(where(consumer_github_id: nil, consumer_owner_id: owner_ids))
  end

  def self.invite!(library, target)
    repo = library.repository
    raise ActiveRecord::RecordNotFound if repo.private?
    # Resolve only public identities. A private app is chosen by its own maintainer.
    client = Octokit::Client.new
    if target.include?("/")
      remote = public_repository(client, target)
      owner = remote.owner
      key = { consumer_github_id: remote.id }
    else
      raise ActiveRecord::RecordNotFound unless target.match?(/\A[\w-]+\z/)
      owner = client.user(target)
      key = { consumer_owner_id: owner.id, consumer_github_id: nil }
    end
    repo.with_current_installation do
      enrollment = repo.producer_enrollments.lock.find_or_create_by!(**key) do |record|
        record.assign_attributes(producer_owner_id: repo.github_installation.account.github_id,
          producer_name: repo.full_name, consumer_owner_id: owner.id, consumer_owner_login: owner.login)
      end
      raise ActiveRecord::RecordNotFound unless enrollment.consumer_owner_id == owner.id
      enrollment.approve_producer!(repo)
    end
  end

  def self.request!(app, target, **options)
    remote = public_repository(Octokit::Client.new, target)
    app.with_current_installation do
      enrollment = app.app_enrollments.lock.find_or_create_by!(producer_github_id: remote.id) do |record|
        record.assign_attributes(producer_name: remote.full_name, producer_owner_id: remote.owner.id,
          consumer_owner_id: app.github_installation.account.github_id, consumer_owner_login: app.owner)
      end
      raise ActiveRecord::RecordNotFound unless enrollment.producer_owner_id == remote.owner.id
      enrollment.approve_consumer!(app, **options)
    end
  end

  def self.public_repository(client, name)
    raise ActiveRecord::RecordNotFound unless name.match?(%r{\A[\w-]+/[\w.-]+\z})
    repo = client.repository(name)
    raise ActiveRecord::RecordNotFound unless repo.visibility == "public"
    repo
  end
  private_class_method :public_repository

  def approve_producer!(repo)
    repo.with_current_installation do
      with_lock do
        raise ActiveRecord::RecordNotFound unless producer_repository?(repo) && repo.libraries.exists?
        update!(producer_approved: true, producer_name: repo.full_name)
        schedule_discovery
        self
      end
    end
  end

  def approve_consumer!(repo, lockfile:, allow_forks:)
    repo.with_current_installation do
      with_lock do
        raise ActiveRecord::RecordNotFound unless consumer_repository?(repo)
        existing = repo.app_enrollments.lock.find_by(producer_github_id: producer_github_id) unless consumer_github_id?
        if existing
          raise ActiveRecord::RecordNotFound unless existing.producer_owner_id == producer_owner_id && existing.consumer_repository?(repo)
          existing.producer_approved ||= producer_approved?
          existing.record_consent!(repo, lockfile, allow_forks)
          destroy!
          existing
        else
          record_consent!(repo, lockfile, allow_forks)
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

  def public_app_name
    app.full_name if consented_private == false && app && !app.private? && app.github_visibility_matches?
  end

  def active?
    producer_approved? && !consented_private.nil? && producer && !producer.private? && !producer.archived? &&
      producer.github_installation.active? && producer.github_installation.account.github_id == producer_owner_id &&
      app && !app.archived? && app.private? == consented_private && app.github_installation.active? &&
      app.github_installation.account.github_id == consumer_owner_id
  end

  def pause!
    consumers.destroy_all
    update!(consented_private: nil, allow_forks: false)
  end

  protected

  def consumer_repository?(repo)
    repo.github_installation.account.github_id == consumer_owner_id && (consumer_github_id.nil? || consumer_github_id == repo.github_id)
  end

  def record_consent!(repo, lockfile, allow_forks)
    assign_attributes(app: repo, consumer_owner_login: repo.owner, consented_private: repo.private?, lockfile: lockfile, allow_forks: allow_forks)
    if persisted? && (will_save_change_to_lockfile? || will_save_change_to_consented_private?)
      consumers.destroy_all
    elsif will_save_change_to_allow_forks? && !allow_forks?
      Execution.where(consumer: consumers, compatibility_run: CompatibilityRun.where(fork: true), status: "pending").find_each do |execution|
        execution.finish!("incomplete", "coverage_changed")
      end
    end
    save!
    schedule_discovery
    self
  rescue ActiveRecord::RecordNotUnique => error
    # A named producer invitation can arrive while an owner invitation is being claimed.
    constraint = error.cause.result.error_field(PG::Result::PG_DIAG_CONSTRAINT_NAME)
    raise unless constraint == "index_enrollments_on_producer_github_id_and_consumer_github_id"
    errors.add(:app, :taken)
    raise ActiveRecord::RecordInvalid.new(self)
  end

  private

  def producer_repository?(repo)
    repo.github_id == producer_github_id && !repo.private? && repo.github_installation.account.github_id == producer_owner_id
  end

  def schedule_discovery
    DiscoveryJob.perform_later(app) if active?
  end
end

# == Schema Information
#
# Table name: enrollments
# Database name: primary
#
#  id                   :uuid             not null, primary key
#  allow_forks          :boolean          default(FALSE), not null
#  consented_private    :boolean
#  consumer_owner_login :string           not null
#  lockfile             :string
#  producer_approved    :boolean          default(FALSE), not null
#  producer_name        :string           not null
#  created_at           :datetime         not null
#  updated_at           :datetime         not null
#  consumer_github_id   :bigint
#  consumer_owner_id    :bigint           not null
#  producer_github_id   :bigint           not null
#  producer_owner_id    :bigint           not null
#
# Indexes
#
#  index_enrollments_on_producer_github_id_and_consumer_github_id  (producer_github_id,consumer_github_id) UNIQUE
#  index_enrollments_on_producer_github_id_and_consumer_owner_id   (producer_github_id,consumer_owner_id) UNIQUE WHERE (consumer_github_id IS NULL)
#
