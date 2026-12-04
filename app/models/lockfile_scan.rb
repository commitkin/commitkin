require "base64"

# Finds which registered packages a repository's default-branch lockfiles use, and records them as
# consumers. The scan remembers what it last read so an unchanged branch is not parsed again.
class LockfileScan < ApplicationRecord
  # Discovery reads these lockfiles only beside the manifest that declares the app.
  LOCKFILE_MANIFESTS = { "composer.lock" => "composer.json", "Cargo.lock" => "Cargo.toml", "package-lock.json" => "package.json", "uv.lock" => "pyproject.toml" }.freeze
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
        sha = api.branch(repository.full_name, repository.default_branch).commit.sha
        scope = Digest::SHA256.hexdigest([ libraries.map(&:id).sort, enrollments.map { |e| [ e.id, e.lockfile, e.updated_at.to_f ] }.sort ].to_json)
        return if revision == sha && scope_digest == scope
        tree = entries(api, sha).to_h
        names = libraries.flat_map(&:lockfile_names).uniq
        files = tree.select do |path, _|
          name = File.basename(path)
          manifest = LOCKFILE_MANIFESTS[name]
          names.include?(name) && (!manifest || tree.key?(path.delete_suffix(name) + manifest))
        end.sort
        pip_manifests = files.filter_map do |path, _|
          next unless File.basename(path) == "requirements.txt"
          manifest = path.delete_suffix("requirements.txt") + "pyproject.toml"
          [ path, tree[manifest] ] if tree.key?(manifest)
        end.to_h
        go_files = GoManifest.discovery_files(tree) if names.include?("go.mod")
        cargo_files = tree.select { |path, _| File.basename(path) == "Cargo.toml" } if names.include?("Cargo.lock")
        composer_manifests = files.filter_map do |path, _|
          [ path, tree.fetch(path.delete_suffix("composer.lock") + "composer.json") ] if File.basename(path) == "composer.lock"
        end.to_h
        cargo_manifests = {}
        workspaces = {}
        digest = Digest::SHA256.hexdigest([ files, pip_manifests, go_files, cargo_files, composer_manifests ].to_json)
        if lockfiles_digest == digest && scope_digest == scope
          update!(revision: sha)
          return
        end
        paths = files.map(&:first).to_set
        seen = []
        files.each do |path, blob|
          filename = File.basename(path)
          allowed = libraries.select do |library|
            next false unless library.lockfile_names.include?(filename)
            if (enrollment = external[library.id])
              enrollment.lockfile == path
            else
              filename != "requirements.txt" || !paths.include?(path.delete_suffix(filename) + "uv.lock")
            end
          end
          next if allowed.empty?
          found = begin
            lock = parse_lockfile(api, tree, path, read_blob(api, blob), cargo_manifests)
            go_options = go_match_options(api, path, go_files, workspaces) if filename == "go.mod"
            lock && allowed.index_with { |library| match_library(lock, library, go_options) }
          rescue *UNREADABLE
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

  def read_blob(api, sha)
    Base64.decode64(api.blob(repository.full_name, sha).content)
  end

  # Returns nil for an unsupported lockfile version.
  def parse_lockfile(api, tree, path, contents, cargo_manifests)
    filename = File.basename(path)
    directory = path.delete_suffix(filename)
    case filename
    when "composer.lock" then ComposerLockfile.parse(contents, read_blob(api, tree.fetch(directory + "composer.json")))
    when "Cargo.lock" then parse_cargo_lockfile(api, path, contents, tree, cargo_manifests)
    when "go.mod" then GoManifest.parse(contents)
    when "package-lock.json" then NpmLockfile.parse(contents)
    when "uv.lock" then PythonLockfile.uv(contents)
    when "requirements.txt"
      manifest = tree[directory + "pyproject.toml"]
      PythonLockfile.pip(contents, manifest: manifest && read_blob(api, manifest))
    else
      Bundler::LockfileParser.new(contents)
    end
  end

  def match_library(lock, library, go_options)
    if library.rubygems?
      spec = lock.specs.find { |item| item.name == library.name }
      { locked_version: spec.version.to_s, direct: lock.dependencies.key?(library.name) } if spec
    elsif library.go?
      lock.match(library.name, **go_options)
    else
      lock.match(library.name)
    end
  end

  # A go.work that uses the module, or one that can't be read, makes it a workspace module.
  def go_match_options(api, path, go_files, workspaces)
    member = GoManifest.workspace_paths(path).any? do |workspace|
      next unless (work_sha = go_files[workspace])
      work = workspaces.fetch(work_sha) { workspaces[work_sha] = GoManifest.parse(read_blob(api, work_sha), workspace: true) }
      work.nil? || work.includes_module?(workspace, path)
    end
    directory = path.delete_suffix("go.mod")
    { workspace: member, vendor: go_files.key?(directory + "vendor"), checksum: go_files.key?(directory + "go.sum") }
  end

  def parse_cargo_lockfile(api, path, contents, files, manifests)
    read = ->(file) do
      blob = files.fetch(file)
      manifests[blob] ||= TomlRB.parse(read_blob(api, blob))
    end
    ancestors = CargoLockfile.ancestor_paths(path).filter_map do |file, relative|
      [ read.call(file), relative ] if files.key?(file)
    end
    manifest = read.call(path.delete_suffix("Cargo.lock") + "Cargo.toml")
    CargoLockfile.parse(contents, manifest, ancestors:)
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
