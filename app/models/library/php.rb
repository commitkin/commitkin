class Library::PHP < Library
  LOCKFILES = { "composer.lock" => ComposerLockfile }.freeze
  MANIFEST = manifest_pattern("composer.json")

  validates :name, format: { with: ComposerLockfile::NAME }
  validates :manifest_path, format: { with: MANIFEST }

  def register
    if MANIFEST.match?(manifest_path.to_s)
      manifest = repository.github_installation.with_rest_client { |api| read_manifest(api, manifest_path) }
      if manifest && manifest.fetch("type", "library") == "library" && ComposerLockfile::NAME.match?(manifest["name"])
        self.name = manifest["name"]
        return super
      end
    end
    reject_manifest(:invalid_composer_manifest)
  rescue *MALFORMED_MANIFEST => exception
    reject_malformed_manifest(:invalid_composer_manifest, exception)
  end

  def test_command?(args, _framework)
    args.shift if args.first == "php"
    return false unless %w[vendor/bin/phpunit ./vendor/bin/phpunit].include?(args.shift)
    until args.empty?
      value = args.shift
      if value.match?(/\A(?:--filter|--testsuite|--configuration|-c)(?:=|\z)/)
        value = value.split("=", 2)[1] || args.shift
        return false if value.blank? || value.start_with?("-")
      elsif !value.match?(%r{\A[\w./-]+\z}) || value.start_with?("/", "-") || value.split("/").include?("..")
        return false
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
