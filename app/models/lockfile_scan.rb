require "base64"
require "bundler"

# Finds which registered gems a repository's default-branch lockfiles use, and records them as
# consumers. The scan remembers what it last read so an unchanged branch is not parsed again.
class LockfileScan < ApplicationRecord
  belongs_to :repository

  def refresh
    installation = repository.github_installation
    return if repository.archived? || installation.suspended? || repository.default_branch.blank?
    libraries = Library.joins(:repository).where(repositories: { github_installation_id: installation.id, archived: false }).where.not(repository:).to_a

    # Serialize snapshots. An old push delivery always reads today's default branch.
    repository.with_lock do
      enrollments = Enrollment.active.where(consumer_github_id: repository.github_id).lock("FOR UPDATE OF enrollments").preload(producer: :library).to_a
      external = enrollments.index_by { |enrollment| enrollment.producer.library&.id }
      libraries += Library.where(id: external.keys).to_a
      return if libraries.empty?
      installation.with_rest_client do |api|
        sha = api.branch(repository.full_name, repository.default_branch).commit.sha
        scope = Digest::SHA256.hexdigest([ libraries.map(&:id).sort, enrollments.map { |e| [ e.id, e.lockfile, e.updated_at.to_f ] }.sort ].to_json)
        return if revision == sha && scope_digest == scope
        files = entries(api, sha).select { |path, _blob| File.basename(path) == "Gemfile.lock" }.sort
        digest = Digest::SHA256.hexdigest(files.to_json)
        if lockfiles_digest == digest && scope_digest == scope
          update!(revision: sha)
          return
        end
        seen = []
        files.each do |path, blob|
          allowed = libraries.reject { |library| external[library.id] && external[library.id].lockfile != path }
          next if allowed.empty?
          lock = Bundler::LockfileParser.new(Base64.decode64(api.blob(repository.full_name, blob).content))
          allowed.each do |library|
            enrollment = external[library.id]
            spec = lock.specs.find { |item| item.name == library.name }
            next unless spec
            match = repository.consumers.find_or_initialize_by(library: library, lockfile: path)
            match.update!(enrollment: enrollment, locked_version: spec.version.to_s, direct: lock.dependencies.key?(library.name))
            seen << match.id
          end
        end
        repository.consumers.where(library: libraries).where.not(id: seen).destroy_all
        update!(revision: sha, scope_digest: scope, lockfiles_digest: digest)
      end
    end
  end

  private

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
