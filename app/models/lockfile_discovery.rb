require "base64"
require "bundler"

class LockfileDiscovery
  def initialize(repository)
    @repository = repository
  end

  def refresh
    installation = @repository.github_installation
    return if @repository.archived? || installation.suspended? || @repository.default_branch.blank?
    libraries = Library.joins(:repository).where(repositories: { github_installation_id: installation.id, archived: false }).where.not(repository: @repository).to_a

    # Serialize snapshots. An old push delivery always reads today's default branch.
    @repository.with_lock do
      enrollments = Enrollment.where(consumer_github_id: @repository.github_id, producer_approved: true).lock.preload(producer: :libraries).select(&:active?)
      external = enrollments.index_by { |enrollment| enrollment.producer.libraries.first&.id }
      libraries += Library.where(id: external.keys).to_a
      return if libraries.empty?
      installation.with_rest_client do |api|
        sha = api.branch(@repository.full_name, @repository.default_branch).commit.sha
        library_key = Digest::SHA256.hexdigest([ libraries.map(&:id).sort, enrollments.map { |e| [ e.id, e.lockfile, e.updated_at.to_f ] }.sort ].to_json)
        return if @repository.discovery_sha == sha && @repository.discovery_libraries == library_key
        files = entries(api, sha).select { |path, _blob| File.basename(path) == "Gemfile.lock" }.sort
        digest = Digest::SHA256.hexdigest(files.to_json)
        if @repository.lockfile_digest == digest && @repository.discovery_libraries == library_key
          @repository.update!(discovery_sha: sha)
          return
        end
        seen = []
        files.each do |path, blob|
          allowed = libraries.reject { |library| external[library.id] && external[library.id].lockfile != path }
          next if allowed.empty?
          lock = Bundler::LockfileParser.new(Base64.decode64(api.blob(@repository.full_name, blob).content))
          allowed.each do |library|
            enrollment = external[library.id]
            spec = lock.specs.find { |item| item.name == library.name }
            next unless spec
            match = @repository.consumers.find_or_initialize_by(library: library, lockfile: path)
            match.update!(enrollment: enrollment, locked_version: spec.version.to_s, direct: lock.dependencies.key?(library.name))
            seen << match.id
          end
        end
        @repository.consumers.where(library: libraries).where.not(id: seen).destroy_all
        @repository.update!(discovery_sha: sha, discovery_libraries: library_key, lockfile_digest: digest)
      end
    end
  end

  private

  def entries(api, sha)
    tree = api.tree(@repository.full_name, sha, recursive: true)
    return tree.tree.filter_map { |e| [ e.path, e.sha ] if e.type == "blob" && e.mode == "100644" } unless tree.truncated

    pending = [ [ "", sha ] ]
    files = []
    until pending.empty?
      prefix, revision = pending.pop
      api.tree(@repository.full_name, revision).tree.each do |entry|
        path = prefix + entry.path
        pending << [ path + "/", entry.sha ] if entry.type == "tree"
        files << [ path, entry.sha ] if entry.type == "blob" && entry.mode == "100644"
      end
    end
    files
  end
end
