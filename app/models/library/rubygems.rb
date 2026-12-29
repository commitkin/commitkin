class Library::RubyGems < Library
  LOCKFILES = { "Gemfile.lock" => GemLockfile }.freeze

  validates :name, format: { with: /\A[a-zA-Z0-9][a-zA-Z0-9_.-]*\z/ }
  validates :manifest_path, format: { with: %r{\A(?:[\w-]+/)*[\w.-]+\.gemspec\z} }

  # A gemspec is Ruby code, so the maintainer enters the gem's name.
  def reads_name_from_manifest?
    false
  end

  def test_command?(args, _framework)
    (args.first(3) == %w[bundle exec rspec] || args.first(4) == %w[bundle exec rails test] ||
      args.first(4) == %w[bundle exec rake test] || args.first(2) == %w[bin/rails test]) && args.exclude?("--dry-run")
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
