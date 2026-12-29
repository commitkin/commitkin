class Library::Rust < Library
  LOCKFILES = { "Cargo.lock" => CargoLockfile }.freeze
  MANIFEST = manifest_pattern("Cargo.toml")

  validates :name, format: { with: CargoLockfile::NAME }
  validates :manifest_path, format: { with: MANIFEST }

  def register
    if MANIFEST.match?(manifest_path.to_s)
      self.name = repository.github_installation.with_rest_client do |api|
        contents = manifest_contents(api, manifest_path)
        next unless contents
        manifest = TomlRB.parse(contents)
        ancestors = CargoLockfile.ancestor_paths(manifest_path).filter_map do |path, relative|
          begin
            parent = manifest_contents(api, path)
          rescue Octokit::NotFound
            next
          end
          [ TomlRB.parse(parent), relative ] if parent
        end
        if CargoLockfile.workspace?(manifest, ancestors)
          errors.add(:manifest_path, :rust_workspace)
          next
        end
        manifest.dig("package", "name")
      end
      return super if CargoLockfile::NAME.match?(name.to_s)
      return false if errors.any?
    end
    reject_manifest(:invalid_cargo_manifest)
  rescue *MALFORMED_MANIFEST => exception
    reject_malformed_manifest(:invalid_cargo_manifest, exception)
  end

  def test_command?(args, _framework)
    return false unless args.shift(2) == %w[cargo test]
    filter = false
    until args.empty?
      arg = args.shift
      case arg
      when "--" then return (args - %w[--exact --ignored --include-ignored]).empty?
      when "--lib", "--tests", "--all-features", "--no-default-features"
      when /\A(?:--features|-F|--test)(?:=(.*))?\z/
        value = Regexp.last_match(1) || args.shift
        return false if value.blank? || value.start_with?("-")
      else
        return false if filter || arg.start_with?("-")
        filter = true
      end
    end
    true
  end

  def selects_version_per_side?
    true
  end
end

# == Schema Information
#
# Table name: libraries
# Database name: primary
#
#  id                            :uuid             not null, primary key
#  ecosystem                     :string           not null
#  manifest_path                 :string           not null
#  name                          :string           not null
#  public_discovery_refreshed_at :datetime
#  created_at                    :datetime         not null
#  updated_at                    :datetime         not null
#  repository_id                 :uuid             not null
#
# Indexes
#
#  index_libraries_on_repository_id  (repository_id) UNIQUE
#
# Foreign Keys
#
#  fk_rails_...  (repository_id => repositories.id)
#
