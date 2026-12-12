# Finds which registered packages a repository's default-branch lockfiles use, and records them as
# consumers. The scan remembers what it last read so an unchanged branch is not parsed again.
class LockfileScan < ApplicationRecord
  # Bump when a reader change requires rescanning unchanged files.
  CACHE_VERSION = 1

  # Lockfiles come from customer repositories, so one that doesn't have its tool's shape is unreadable.
  UNREADABLE = [ JSON::ParserError, TomlRB::Error, Bundler::LockfileError, TypeError, NoMethodError ].freeze

  belongs_to :repository

  def refresh
    installation = repository.github_installation
    return if repository.archived? || installation.suspended? || repository.default_branch.blank?
    libraries = installation.libraries.merge(Repository.active).where.not(repository:).to_a

    # Serialize snapshots. An old push delivery always reads today's default branch.
    repository.with_lock do
      enrollments = Enrollment.active.where(consumer_github_id: repository.github_id).lock("FOR UPDATE OF enrollments").preload(producer: :library).to_a
      external = enrollments.index_by { |enrollment| enrollment.producer.library&.id }
      libraries += Library.where(id: external.keys).to_a
      return if libraries.empty?
      installation.with_rest_client do |api|
        sha = default_branch_revision(api)
        return unless sha
        scope = Digest::SHA256.hexdigest([ CACHE_VERSION, libraries.map(&:id).sort, enrollments.map { |e| [ e.id, e.lockfile, e.updated_at.to_f ] }.sort ].to_json)
        return if revision == sha && scope_digest == scope
        files = Lockfile::Files.new(entries(api, sha).to_h) { read_blob(api, it) }
        readers = libraries.map(&:lockfiles).reduce({}, :merge)
        lockfiles = files.paths.filter_map do |path|
          reader = readers[File.basename(path)]
          [ path, reader ] if reader&.discoverable?(path, files)
        end
        digest = Digest::SHA256.hexdigest(lockfiles.map { |path, reader| [ path, files.sha(path), reader.companions(path, files) ] }.to_json)
        if lockfiles_digest == digest && scope_digest == scope
          update!(revision: sha)
          return
        end
        seen = []
        lockfiles.each do |path, reader|
          allowed = libraries.select do |library|
            next false unless library.lockfiles.key?(File.basename(path))
            enrollment = external[library.id]
            enrollment ? enrollment.lockfile == path : !reader.superseded?(path, files)
          end
          next if allowed.empty?
          found = begin
            lock = reader.read(path, files.read(path), files)
            lock && allowed.index_with { lock.match(it.name) }
          rescue *UNREADABLE => error
            # A lockfile of the wrong shape and a bug in its reader both raise these, so they're reported.
            Rails.error.report(error, handled: true, severity: :warning) if error.is_a?(TypeError) || error.is_a?(NoMethodError)
            nil
          end
          unless found
            # An unreadable or unsupported lockfile keeps its consumers until it parses again.
            seen.concat(repository.consumers.where(library: allowed, lockfile: path).ids)
            next
          end
          found.each do |library, attributes|
            next unless attributes
            match = repository.consumers.lock.find_or_initialize_by(library:, lockfile: path)
            match.disable! if attributes[:discovery_issue] && match.configuration_key?
            match.update!(**attributes, enrollment: external[library.id])
            seen << match.id
          end
        end
        repository.consumers.where(library: libraries).where.not(id: seen).destroy_all
        update!(revision: sha, scope_digest: scope, lockfiles_digest: digest)
      end
    end
  end

  private

  def default_branch_revision(api)
    api.branch(repository.full_name, repository.default_branch).commit.sha
  rescue Octokit::NotFound
    # New repositories can advertise a default branch before the first push creates it.
    return if api.branches(repository.full_name, per_page: 1).empty?

    branch = repository.refresh_default_branch(api)
    raise unless branch

    api.branch(repository.full_name, branch).commit.sha
  end

  def read_blob(api, sha)
    GitHub::API.decode_text(api.blob(repository.full_name, sha).content)
  end

  def entries(api, sha)
    tree = api.tree(repository.full_name, sha, recursive: true)
    return tree.tree.filter_map { |e| [ e.path, e.sha ] if e.type == "blob" && e.mode == "100644" } unless tree.truncated

    pending = [ [ "", sha ] ]
    files = []
    until pending.empty?
      prefix, revision = pending.pop
      api.tree(repository.full_name, revision).tree.each do |entry|
        path = prefix + entry.path
        pending << [ path + "/", entry.sha ] if entry.type == "tree"
        files << [ path, entry.sha ] if entry.type == "blob" && entry.mode == "100644"
      end
    end
    files
  end
end

# == Schema Information
#
# Table name: lockfile_scans
# Database name: primary
#
#  id               :uuid             not null, primary key
#  lockfiles_digest :string           not null
#  revision         :string           not null
#  scope_digest     :string           not null
#  created_at       :datetime         not null
#  updated_at       :datetime         not null
#  repository_id    :uuid             not null
#
# Indexes
#
#  index_lockfile_scans_on_repository_id  (repository_id) UNIQUE
#
# Foreign Keys
#
#  fk_rails_...  (repository_id => repositories.id) ON DELETE => cascade
#
